package edit

import (
	"fmt"
	"slices"
	"unicode"

	"github.com/ksysoev/wsget/pkg/terminal"
)

const (
	clearBelow = "\x1b[J"
	// deleteRows removes rows, the one with the cursor first. The rows below them move up.
	deleteRows = "\x1b[%dM"
	// wrapRow moves the cursor to the next row after the last column was written. Until something follows,
	// a terminal keeps the cursor in the full row.
	wrapRow  = " " + ReturnCarriage
	tab      = '\t'
	tabWidth = 8
	// joiner makes one character of the emoji before and after it.
	joiner = '\u200d'
)

// cell is a place on the screen, relative to the row where the text starts.
type cell struct {
	row    int
	column int
	// isJoined is true after a joiner: a wide character that follows takes no columns.
	isJoined bool
}

// shown returns the characters of the text from the position from up to the position to as the screen shows them:
// control characters are visible escapes, so that they have no effect on the terminal. Newlines and tabs stay,
// and a carriage return before a newline is left out. The result may share the memory of the text.
func shown(text []rune, from, to int) []rune {
	if !slices.ContainsFunc(text[from:to], isEscaped) {
		return text[from:to]
	}

	output := make([]rune, 0, to-from)

	for i := from; i < to; i++ {
		switch r := text[i]; {
		case !isEscaped(r):
			output = append(output, r)
		case r == '\r' && i+1 < len(text) && text[i+1] == NewLine:
		default:
			output = append(output, []rune(terminal.EscapeControls(string(r)))...)
		}
	}

	return output
}

// isEscaped reports whether r is a control character that is shown as an escape, or not at all.
func isEscaped(r rune) bool {
	return r != NewLine && r != tab && unicode.IsControl(r)
}

// layout tells where a terminal shows the characters of a text. An escape takes the place of several characters,
// so end, advance, rowOf and rowStart work with what the function shown returns.
type layout struct {
	// columns is the width of the terminal, or 0 if it is unknown. Then only line breaks start a new row.
	columns int
	// rows is the number of rows the editor may use, or 0 if it is unknown. Then a text of any height fits.
	rows int
	// start is the column of the first character.
	start int
}

// cellOf returns the cell where the character of the text at pos starts, or the one after the text if pos is its length.
func (l layout) cellOf(text []rune, pos int) cell {
	return l.end(shown(text, 0, pos))
}

// end returns the cell after the text. After a full row, it is the first cell of the next one.
func (l layout) end(text []rune) cell {
	return l.advanceAll(cell{column: l.start}, text)
}

// advanceAll returns the cell after the text, if it is written at the given cell.
func (l layout) advanceAll(at cell, text []rune) cell {
	for _, r := range text {
		at = l.advance(at, r)
	}

	return at
}

// advance returns the cell after r, if r is written at the given cell.
func (l layout) advance(at cell, r rune) cell {
	isJoined := at.isJoined
	at.isJoined = r == joiner

	switch r {
	case NewLine:
		return cell{row: at.row + 1}
	case tab:
		at.column += tabWidth - at.column%tabWidth

		// A tab does not wrap: it stops in the last column.
		if l.columns > 0 {
			at.column = min(at.column, l.columns-1)
		}

		return at
	}

	taken := cellWidth(r)
	if isJoined && taken > 1 {
		return at
	}

	if l.isTooWide(at, taken) {
		at = cell{row: at.row + 1}
	}

	at.column += taken

	if l.columns > 0 && at.column >= l.columns {
		return cell{row: at.row + 1}
	}

	return at
}

// isTooWide reports whether a character that takes the given number of columns goes to the next row, because it
// does not fit in the row of the given cell. That happens to a wide character in the last column.
func (l layout) isTooWide(at cell, taken int) bool {
	return l.columns > 0 && at.column > 0 && at.column+taken > l.columns
}

// rowOf returns the row where the character at pos is shown, if the text before it ends at the given cell.
func (l layout) rowOf(text []rune, pos int, at cell) int {
	switch {
	case isCombining(text, pos):
		// It is in the cell of the character before it, which may have filled its row.
		if at.column == 0 && at.row > 0 && text[pos-1] != NewLine {
			return at.row - 1
		}
	case !movesCursor(text[pos]) && l.isTooWide(at, cellWidth(text[pos])):
		return at.row + 1
	}

	return at.row
}

// rowStart returns the position of the first character that is shown in the given row.
func (l layout) rowStart(text []rune, row int) int {
	at := cell{column: l.start}

	for i, r := range text {
		if l.rowOf(text, i, at) >= row {
			return i
		}

		at = l.advance(at, r)
	}

	return len(text)
}

// fits reports whether all rows of the text fit on the screen.
func (l layout) fits(text []rune) bool {
	return l.rows == 0 || l.cellOf(text, len(text)).row < l.rows
}

// scroll returns the first visible row of a text that ends in the row last, with the cursor in the given row.
// It is as near as possible to top, the first visible row before. All of a text that fits is visible.
func (l layout) scroll(top, cursor, last int) int {
	if l.rows == 0 {
		return 0
	}

	top = max(min(top, cursor), cursor-l.rows+1)

	return min(top, max(last-l.rows+1, 0))
}

// isPlain reports whether every character of the text takes one column, or starts a new line,
// every line of it takes one row and starts in the first column, and all its rows fit on the screen.
func (l layout) isPlain(text []rune) bool {
	if l.start != 0 {
		return false
	}

	row, column := 0, 0

	for _, r := range text {
		if r == NewLine {
			row++
			column = 0

			if l.rows > 0 && row >= l.rows {
				return false
			}

			continue
		}

		column++

		if r == tab || cellWidth(r) != 1 || (l.columns > 0 && column >= l.columns) {
			return false
		}
	}

	return true
}

// cellWidth returns the number of columns r takes: none if it is a control character or modifies the previous one.
// Unlike runeWidth, it must not be too high: the editor would erase rows above its text.
func cellWidth(r rune) int {
	if r >= ' ' && r <= '~' {
		return 1
	}

	if unicode.IsControl(r) || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}

	// Korean vowels and final consonants join the syllable before them, and skin tones the emoji.
	if (r >= '\u1160' && r <= '\u11ff') || (r >= '\U0001f3fb' && r <= '\U0001f3ff') {
		return 0
	}

	return runeWidth(r)
}

// isCombining reports whether the text has a character at pos that is shown in the cell of the one before it.
func isCombining(text []rune, pos int) bool {
	if pos >= len(text) || unicode.IsControl(text[pos]) {
		return false
	}

	taken := cellWidth(text[pos])

	return taken == 0 || (taken > 1 && pos > 0 && text[pos-1] == joiner)
}

// movesCursor reports whether r only moves the cursor. After a full row, a terminal does not go on
// in the next one before it.
func movesCursor(r rune) bool {
	return r == NewLine || r == tab
}

// moveCursor returns the codes that move the cursor from one cell to another. Both rows must be on the screen.
func moveCursor(from, to cell) string {
	if from.row == to.row && from.column == to.column {
		return ""
	}

	output := ""

	switch {
	case to.row < from.row:
		output = fmt.Sprintf("\x1b[%dA", from.row-to.row)
	case to.row > from.row:
		output = fmt.Sprintf("\x1b[%dB", to.row-from.row)
	}

	output += ReturnCarriage

	if to.column > 0 {
		output += fmt.Sprintf("\x1b[%dC", to.column)
	}

	return output
}
