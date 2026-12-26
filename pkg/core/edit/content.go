package edit

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	LineUp         = "\x1b[1A"
	LineClear      = "\x1b[2K"
	NewLine        = '\n'
	ReturnCarriage = "\r"
	Backspace      = "\b"
)

// Content is the text of an editor and the position of the cursor in it. Its methods return the output
// that brings the screen up to date with the change they make.
type Content struct {
	// size returns the number of columns and rows of the terminal, or zeros if it is unknown.
	// Without it, the size is unknown too.
	size func() (columns, rows int)
	// prompt is shown in the first row before the text. It is empty if the text starts in the first column.
	prompt string
	text   []rune
	// typed is set while symbols are added at the end of the text, to keep pasting a long text fast.
	typed typedEnd
	// view is the part of the text that is on the screen. The cursor is always in it.
	view view
	pos  int
}

// view tells which rows of the text the screen shows: as many as the layout has room for, from the row top on.
type view struct {
	// layout is the one the text was drawn in. The terminal may have another size since then.
	layout layout
	top    int
}

// typedEnd is the cell after the text in the given layout. It is unknown if isKnown is false.
type typedEnd struct {
	layout  layout
	at      cell
	isKnown bool
}

// NewContent returns a new instance of Content with empty text and position set to 0.
func NewContent() *Content {
	return &Content{
		text: []rune{},
		pos:  0,
	}
}

// ReplaceText replaces the current text with the given text and returns the resulting string.
func (c *Content) ReplaceText(text string) string {
	output := c.Clear()
	l, runes := c.view.layout, []rune(text)

	if !l.fits(runes) {
		return output + c.repaint(l, runes, len(runes))
	}

	c.text = runes
	c.pos = len(c.text)
	written, _ := c.render(l, shown(c.text, 0, len(c.text)), 0)

	return output + written
}

// layout returns the layout of the text in the terminal as it is now. If the size of the terminal has changed, but
// the whole text is on the screen and still fits, there is no need to write it again, so the view gets the new layout.
func (c *Content) layout() layout {
	l := layout{start: textWidth([]rune(c.prompt))}

	if c.size != nil {
		columns, rows := c.size()
		l.columns = max(columns, 0)

		// One row is left for what the open hook writes above the text. The close hook must find it there.
		if rows > 0 {
			l.rows = max(rows-1, 1)
		}
	}

	if c.view.layout != l && c.view.layout.fits(c.text) && l.fits(c.text) {
		c.view.layout = l
	}

	return l
}

// isPlain reports whether the given text is plain in the layout and the screen was drawn in the same layout.
func (c *Content) isPlain(l layout, text []rune) bool {
	return c.view.layout == l && l.isPlain(text)
}

// render returns the output that writes the visible part of text from the given position on, and the cell where it
// leaves the cursor. That is the end of the text, or a place in the last visible row if the text goes on below it.
// The text must be the one of the editor as the function shown returns it, and the position is one in it.
// Everything after the position must be blank on the screen.
func (c *Content) render(l layout, text []rune, from int) (output string, end cell) {
	var written strings.Builder

	at := l.end(text[:from])
	last := c.view.top + l.rows - 1
	isRowFull := false

	for i := from; i < len(text); i++ {
		r := text[i]

		// A line break in the last visible row would scroll the screen.
		if row := l.rowOf(text, i, at); l.rows > 0 && (row > last || (row == last && r == NewLine)) {
			break
		}

		if isRowFull && movesCursor(r) {
			written.WriteString(wrapRow)
		}

		written.WriteRune(r)

		at = l.advance(at, r)

		if movesCursor(r) {
			isRowFull = false
		} else if cellWidth(r) > 0 {
			isRowFull = at.column == 0
		}
	}

	// The cursor stays in the last visible row when that is full.
	if l.rows > 0 && at.row > last {
		return written.String(), cell{row: last, column: -1}
	}

	if isRowFull {
		written.WriteString(wrapRow)
	}

	return written.String(), at
}

// moveTo moves the cursor to the given position and returns the output for that. It works for any text,
// also when it is not plain.
func (c *Content) moveTo(l layout, pos int) string {
	to := l.cellOf(c.text, pos)

	if c.view != (view{layout: l, top: l.scroll(c.view.top, to.row, l.cellOf(c.text, len(c.text)).row)}) {
		return c.repaint(l, c.text, pos)
	}

	from := l.cellOf(c.text, c.pos)
	c.pos = pos

	return moveCursor(from, to)
}

// redraw replaces the text, which must be the same before the position from, and moves the cursor to pos.
// It returns the output that updates the screen. It works for any text, also when it is not plain.
func (c *Content) redraw(l layout, text []rune, from, pos int) string {
	// A character without a width is in the cell of the one before it, so that one is written again too.
	// So is a carriage return: whether it is shown depends on the character after it.
	for from > 0 && (isCombining(c.text, from) || isCombining(text, from) || text[from-1] == '\r') {
		from--
	}

	start, to := l.cellOf(text, from), l.cellOf(text, pos)
	top := l.scroll(c.view.top, to.row, l.cellOf(text, len(text)).row)

	if from == 0 || start.row < top || c.view != (view{layout: l, top: top}) {
		return c.repaint(l, text, pos)
	}

	output := moveCursor(l.cellOf(c.text, c.pos), start) + clearBelow

	c.text = text
	c.pos = pos
	c.typed.isKnown = false
	written, end := c.render(l, shown(text, 0, len(text)), len(shown(text, 0, from)))

	return output + written + moveCursor(end, to)
}

// repaint replaces the text, moves the cursor to pos and returns the output that writes all visible rows again.
func (c *Content) repaint(l layout, text []rune, pos int) string {
	output := c.moveToTop(l) + clearBelow
	to := l.cellOf(text, pos)
	visible := shown(text, 0, len(text))

	c.view = view{layout: l, top: l.scroll(c.view.top, to.row, l.end(visible).row)}
	c.text = text
	c.pos = pos
	c.typed.isKnown = false

	if c.view.top == 0 {
		output += c.prompt
	}

	written, end := c.render(l, visible, l.rowStart(visible, c.view.top))

	return output + written + moveCursor(end, to)
}

// moveToTop returns the output that moves the cursor to the beginning of the first visible row.
func (c *Content) moveToTop(l layout) string {
	row := 0

	if c.view.layout == l {
		row = l.cellOf(c.text, c.pos).row - c.view.top
	} else {
		// The terminal has another size now, and it has wrapped the visible text again.
		beforeCursor := shown(c.text, 0, c.pos)

		start := c.view.layout.rowStart(shown(c.text, 0, len(c.text)), c.view.top)
		if start > 0 {
			l.start = 0
		}

		row = l.end(beforeCursor[min(start, len(beforeCursor)):]).row
	}

	return moveCursor(cell{row: row, column: -1}, cell{})
}

// appendSymbol adds a symbol at the end of the text, where the cursor is, and returns the output for that.
func (c *Content) appendSymbol(l layout, symbol rune) string {
	// A carriage return at the end is shown as an escape, but not when a newline follows.
	if c.view.layout != l || (symbol == NewLine && c.PrevSymbol() == '\r') {
		return c.redraw(l, append(c.without(c.pos, c.pos), symbol), c.pos, c.pos+1)
	}

	if !c.typed.isKnown || c.typed.layout != l {
		c.typed = typedEnd{layout: l, at: l.cellOf(c.text, len(c.text)), isKnown: true}
	}

	visible := shown([]rune{symbol}, 0, 1)
	before, after := c.typed.at, l.advanceAll(c.typed.at, visible)
	output := ""

	if hidden := after.row - c.view.top - l.rows + 1; l.rows > 0 && hidden > 0 {
		top := cell{row: c.view.top}

		// The row with the cursor would be hidden too.
		if hidden > before.row-top.row {
			return c.redraw(l, append(c.without(c.pos, c.pos), symbol), c.pos, c.pos+1)
		}

		// Writing all rows again for each new one would make pasting a long text slow.
		output = moveCursor(before, top) + fmt.Sprintf(deleteRows, hidden) +
			moveCursor(top, cell{row: before.row - hidden, column: before.column})
		c.view.top += hidden
	}

	c.typed.at = after
	c.text = append(c.text, symbol)
	c.pos++

	if l.columns == 0 {
		return output + string(visible)
	}

	last := c.pos - 1

	switch {
	case !isCombining(c.text, last):
		if cellWidth(visible[0]) > 0 && c.typed.at.column == 0 {
			return output + string(visible) + wrapRow
		}
	case before.column == 0 || cellWidth(symbol) > 0:
		// The cursor may already be in the row after the character that the symbol belongs to,
		// and a terminal joins only the emoji that are written together.
		return output + c.redraw(l, c.text, last, c.pos)
	}

	return output + string(visible)
}

// lineStart returns the position where the line that contains the given position starts.
func (c *Content) lineStart(pos int) int {
	return lastIndexOf(c.text, pos-1, NewLine) + 1
}

// without returns a copy of the text without the symbols from the position from up to the position to.
func (c *Content) without(from, to int) []rune {
	text := make([]rune, 0, len(c.text))
	text = append(text, c.text[:from]...)

	return append(text, c.text[to:]...)
}

// String returns the string representation of the Content.
func (c *Content) String() string {
	return string(c.text)
}

// ToRequest returns the content as a trimmed string.
func (c *Content) ToRequest() string {
	return strings.TrimSpace(c.String())
}

// MovePositionLeft moves the cursor position one character to the left and returns the ANSI escape sequence
// required to move the cursor to the new position. If the cursor is already at the beginning of the line, it moves
// the cursor to the end of the previous line. If the cursor is already at the beginning of the content, it returns an empty string.
func (c *Content) MovePositionLeft() string {
	if c.pos <= 0 {
		return ""
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, c.pos-1)
	}

	return c.stepLeft()
}

// stepLeft is MovePositionLeft for a plain text and a position that is not at its beginning.
func (c *Content) stepLeft() string {
	c.pos--
	if c.text[c.pos] != NewLine {
		return Backspace
	}

	startPrevLine := lastIndexOf(c.text, c.pos-1, NewLine)
	if startPrevLine == -1 {
		startPrevLine = 0
	} else {
		startPrevLine++
	}

	return LineUp + string(c.text[startPrevLine:c.pos])
}

// MovePositionRight moves the position of the cursor to the right by one character in the content.
// If the position is already at the end of the content, it returns an empty string.
func (c *Content) MovePositionRight() string {
	if c.pos >= len(c.text) {
		return ""
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, c.pos+1)
	}

	c.pos++

	return string(c.text[c.pos-1])
}

// MoveToNextWord moves the cursor to the beginning of the next word in the content and returns the word.
func (c *Content) MoveToNextWord() string {
	if c.pos >= len(c.text) {
		return ""
	}

	pos := c.pos

	// move to the end of the current word
	for pos < len(c.text) && isWord(c.text[pos]) {
		pos++
	}

	// move to the beginning of the next word
	for pos < len(c.text) && !isWord(c.text[pos]) {
		pos++
	}

	if pos == c.pos {
		return ""
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, pos)
	}

	output := string(c.text[c.pos:pos])
	c.pos = pos

	return output
}

// MoveToPrevWord moves the cursor to the beginning of the previous word in the content and returns the word.
func (c *Content) MoveToPrevWord() string {
	if c.pos <= 0 {
		return ""
	}

	pos := c.pos - 1

	// Handle case where case in the beginning of the word
	if pos > 0 && isWord(c.text[pos]) {
		pos--
	}

	// Move to the end of previous word
	for pos > 0 && !isWord(c.text[pos]) {
		pos--
	}

	// Move to the beginning of the previous word
	for pos > 0 && isWord(c.text[pos-1]) {
		pos--
	}

	return c.MoveToPosition(pos)
}

// DeleteToPrevWord deletes characters from the current position to the beginning of current or previous word in the content.
func (c *Content) DeleteToPrevWord() string {
	if c.pos <= 0 {
		return ""
	}

	pos := c.pos - 1

	// Handle case where case in the beginning of the word
	if pos > 0 && isWord(c.text[pos]) {
		pos--
	}

	// Move to the end of previous word
	for pos > 0 && !isWord(c.text[pos]) {
		pos--
	}

	// Move to the beginning of the previous word
	for pos > 0 && isWord(c.text[pos-1]) {
		pos--
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.redraw(l, c.without(pos, c.pos), pos, pos)
	}

	buf := bytes.NewBufferString("")
	for i := c.pos - 1; pos <= i; i-- {
		_, _ = fmt.Fprint(buf, c.RemovePrevSymbol())
	}

	return buf.String()
}

// DeleteToNextWord deletes characters from the current position to the beginning of the next word in the content.
func (c *Content) DeleteToNextWord() string {
	if c.pos >= len(c.text) {
		return ""
	}

	pos := c.pos

	// move to the end of the current word
	for pos < len(c.text) && isWord(c.text[pos]) {
		pos++
	}

	// move to the beginning of the next word
	for pos < len(c.text) && !isWord(c.text[pos]) {
		pos++
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.redraw(l, c.without(c.pos, pos), c.pos, c.pos)
	}

	buf := bytes.NewBufferString("")
	for i := c.pos; i < pos; i++ {
		_, _ = fmt.Fprint(buf, c.RemoveNextSymbol())
	}

	return buf.String()
}

// Clear clears the content and returns the string representation of the cleared content.
// If the content is already empty and has no prompt, it returns an empty string.
// The prompt is written again, because the fuzzy search erases it.
func (c *Content) Clear() string {
	l := c.layout()
	output := ""

	switch {
	case len(c.text) == 0 && c.prompt == "":
	case c.view.layout == l && l.fits(c.text):
		output = c.MoveToEnd()

		for range l.cellOf(c.text, len(c.text)).row {
			output += LineClear + ReturnCarriage + LineUp
		}

		output += LineClear + ReturnCarriage + c.prompt
	default:
		output = c.moveToTop(l) + clearBelow + c.prompt
	}

	c.view = view{layout: l}
	c.text = []rune{}
	c.pos = 0
	c.typed.isKnown = false

	return output
}

// MoveToRowStart moves the cursor position to the start of the current row.
// It updates the cursor position and returns a string of backspace characters
// needed to move the cursor to the start of the row.
// It takes no parameters and returns a string.
// If the cursor is already at the start of the row (position 0), it returns an empty string.
func (c *Content) MoveToRowStart() string {
	if c.pos == 0 {
		return ""
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, c.lineStart(c.pos))
	}

	output := ""

	for c.pos > 0 && c.text[c.pos-1] != NewLine {
		output += Backspace
		c.pos--
	}

	return output
}

// MoveToRowEnd moves the position within the text to the end of the current row.
// It returns the substring from the initial position to the end of the row.
// If the current position is already at or beyond the end of the text, it returns an empty string.
func (c *Content) MoveToRowEnd() string {
	if c.pos >= len(c.text) {
		return ""
	}

	end := c.pos
	for end < len(c.text) && c.text[end] != NewLine {
		end++
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, end)
	}

	output := string(c.text[c.pos:end])
	c.pos = end

	return output
}

// RemovePrevSymbol removes the previous symbol from the content's text at the current position.
// It adjusts the position and updates the text accordingly.
// It returns a string representing the changes to be displayed.
// If the current position is out of bounds, it returns an empty string.
// If the removed symbol is not a newline, it returns a string to clear and update the current line.
// If the removed symbol is a newline, it returns a string to clear and update the previous line(s).
func (c *Content) RemovePrevSymbol() string {
	if c.pos < 1 || c.pos > len(c.text) {
		return ""
	}

	// Without a line break, two plain lines may become one that is not.
	l, text := c.layout(), c.without(c.pos-1, c.pos)
	if !c.isPlain(l, c.text) || !c.isPlain(l, text) {
		return c.redraw(l, text, c.pos-1, c.pos-1)
	}

	c.typed.isKnown = false
	c.pos--
	symbol := c.text[c.pos]

	startCurrentLine, lines := c.GetLinesAfterPosition(c.pos)

	buffer := c.text[:c.pos]

	if c.pos < (len(c.text) - 1) {
		buffer = append(buffer, c.text[c.pos+1:]...)
	}

	c.text = buffer

	if c.pos == len(c.text) && symbol != NewLine {
		return Backspace + " " + Backspace
	}

	if symbol != NewLine {
		endCurrentLine := startCurrentLine + utf8.RuneCountInString(lines[0])
		return LineClear + ReturnCarriage + string(c.text[startCurrentLine:endCurrentLine-1]) + ReturnCarriage + string(c.text[startCurrentLine:c.pos])
	}

	output := LineUp + LineClear + ReturnCarriage + lines[0]
	moveUp := ""

	for i := 1; i < len(lines); i++ {
		output += lines[i] + string(NewLine) + LineClear + ReturnCarriage
		moveUp += LineUp
	}

	if moveUp != "" {
		output += moveUp
		output += ReturnCarriage + lines[0]
	}

	return output
}

// RemoveNextSymbol removes the symbol at the current position in the content's text and returns a string representing the updated text or necessary control characters for display.
// It takes no parameters.
// It returns a string which is the updated text or control characters for display.
// If the current position is out of bounds, it returns an empty string.
// If the symbol at the current position is a newline, it handles the line break and returns the appropriate control characters to update the display.
func (c *Content) RemoveNextSymbol() string {
	if c.pos < 0 || c.pos >= len(c.text) {
		return ""
	}

	// Without a line break, two plain lines may become one that is not.
	l, text := c.layout(), c.without(c.pos, c.pos+1)
	if !c.isPlain(l, c.text) || !c.isPlain(l, text) {
		return c.redraw(l, text, c.pos, c.pos)
	}

	c.typed.isKnown = false

	symbol := c.text[c.pos]

	startCurrentLine, lines := c.GetLinesAfterPosition(c.pos)

	buffer := c.text[:c.pos]

	if c.pos < (len(c.text) - 1) {
		buffer = append(buffer, c.text[c.pos+1:]...)
	}

	c.text = buffer

	if symbol != NewLine {
		endCurrentLine := startCurrentLine + utf8.RuneCountInString(lines[0])
		return LineClear + ReturnCarriage + string(c.text[startCurrentLine:endCurrentLine-1]) + ReturnCarriage + string(c.text[startCurrentLine:c.pos])
	}

	output := ""
	moveUp := ""

	for i := 1; i < len(lines); i++ {
		output += lines[i] + string(NewLine) + LineClear + ReturnCarriage
		moveUp += LineUp
	}

	if moveUp != "" {
		output += moveUp
		output += ReturnCarriage + lines[0]
	}

	return output
}

// InsertSymbol inserts a rune at the current position of the Content object.
// If the position is invalid, it returns an empty string.
// If the inserted symbol is not a newline and the next character is a newline, it returns the inserted symbol.
// If the inserted symbol is a newline, it returns the content of the lines affected by the insertion, with the cursor moved to the beginning of the next line.
func (c *Content) InsertSymbol(symbol rune) string {
	if c.pos < 0 || c.pos > len(c.text) {
		return ""
	}

	l := c.layout()

	if c.pos == len(c.text) {
		return c.appendSymbol(l, symbol)
	}

	buffer := make([]rune, c.pos, len(c.text)+1)
	copy(buffer, c.text[:c.pos])
	buffer = append(buffer, symbol)
	buffer = append(buffer, c.text[c.pos:]...)

	if !c.isPlain(l, buffer) {
		return c.redraw(l, buffer, c.pos, c.pos+1)
	}

	c.typed.isKnown = false
	c.pos++
	c.text = buffer

	if symbol != NewLine && c.text[c.pos] == NewLine {
		return string(symbol)
	}

	startCurrentLine, lines := c.GetLinesAfterPosition(c.pos - 1)

	if symbol != NewLine {
		// here probably I have a room for optimization
		endCurrentLine := startCurrentLine + utf8.RuneCountInString(lines[0])
		return LineClear + ReturnCarriage + string(c.text[startCurrentLine:endCurrentLine]) + ReturnCarriage + string(c.text[startCurrentLine:c.pos])
	}

	output := ""
	for i := 0; i < len(lines); i++ {
		output += LineClear + ReturnCarriage + lines[i]
		if i < len(lines)-1 {
			output += string(NewLine)
		}
	}

	moveUp := ""
	for i := 1; i < len(lines)-1; i++ {
		moveUp += LineUp
	}

	output += moveUp + ReturnCarriage

	return output
}

// MoveToEnd moves the cursor to the end of the content and returns the remaining text.
// If the cursor is already at the end, it returns an empty string.
func (c *Content) MoveToEnd() string {
	if c.pos >= len(c.text) {
		return ""
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, len(c.text))
	}

	output := string(c.text[c.pos:])
	c.pos = len(c.text)

	return output
}

// GetLinesAfterPosition returns the start index of the line containing the given position
// and a slice of strings representing the lines after the given position.
// If the position is before the first line, the start index is 0.
func (c *Content) GetLinesAfterPosition(pos int) (startOfLine int, lines []string) {
	startOfLine = lastIndexOf(c.text, pos-1, NewLine)
	if startOfLine == -1 {
		startOfLine = 0
	} else {
		startOfLine++
	}

	return startOfLine, strings.Split(string(c.text[startOfLine:]), string(NewLine))
}

// PrevSymbol returns the symbol before the current position in the content text.
// If the current position is at the beginning of the text, it returns 0.
func (c *Content) PrevSymbol() rune {
	if c.pos <= 0 {
		return 0
	}

	if c.pos > len(c.text) {
		c.pos = len(c.text)
	}

	return c.text[c.pos-1]
}

// lastIndexOf returns the index of the last occurrence of the given rune in the buffer, starting from the given position.
// If the rune is not found, it returns -1.
func lastIndexOf(buffer []rune, pos int, search rune) int {
	for i := pos; i >= 0; i-- {
		if buffer[i] == search {
			return i
		}
	}

	return -1
}

// isWord returns true if the given rune is a digit or a letter.
func isWord(r rune) bool {
	return unicode.IsDigit(r) || unicode.IsLetter(r)
}

// GetCurrentWord retrieves the word currently under the cursor position.
// It returns a string representing the word or an empty string if the position is at the start.
func (c *Content) GetCurrentWord() string {
	if c.pos <= 0 {
		return ""
	}

	start := c.pos
	for start > 0 && isWord(c.text[start-1]) {
		start--
	}

	return string(c.text[start:c.pos])
}

// GetPosition retrieves the current position value of the Content.
// It takes no parameters.
// It returns an int representing the current position.
func (c *Content) GetPosition() int {
	return c.pos
}

// MoveToPosition moves the current position to the specified index and returns the resultant output string.
// It takes pos of type int, which is the target position relative to the content length.
// It returns a string detailing the changes made while adjusting the position.
// If pos is less than 0, it defaults to 0. If pos exceeds the content length, it defaults to the content's length.
func (c *Content) MoveToPosition(pos int) string {
	if pos < 0 {
		pos = 0
	}

	if pos > len(c.text) {
		pos = len(c.text)
	}

	if l := c.layout(); !c.isPlain(l, c.text) {
		return c.moveTo(l, pos)
	}

	var output strings.Builder

	for c.pos > pos {
		output.WriteString(c.stepLeft())
	}

	output.WriteString(string(c.text[c.pos:pos]))
	c.pos = pos

	return output.String()
}
