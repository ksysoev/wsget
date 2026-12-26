package edit

import (
	"fmt"
	"unicode"
)

const (
	clearBelow = "\x1b[J"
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

// layout tells where a terminal shows the characters of a text.
type layout struct {
	// columns is the width of the terminal, or 0 if it is unknown. Then only line breaks start a new row.
	columns int
	// start is the column of the first character.
	start int
}

// end returns the cell after the text. After a full row, it is the first cell of the next one.
func (l layout) end(text []rune) cell {
	at := cell{column: l.start}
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
	case '\r':
		return cell{row: at.row}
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

	// A wide character does not fit in the last column.
	if l.columns > 0 && at.column > 0 && at.column+taken > l.columns {
		at = cell{row: at.row + 1}
	}

	at.column += taken

	if l.columns > 0 && at.column >= l.columns {
		return cell{row: at.row + 1}
	}

	return at
}

// isPlain reports whether every character of the text takes one column, or starts a new line,
// and every line of it takes one row and starts in the first column.
func (l layout) isPlain(text []rune) bool {
	if l.start != 0 {
		return false
	}

	column := 0

	for _, r := range text {
		if r == NewLine {
			column = 0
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
	return r == NewLine || r == tab || r == '\r'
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
