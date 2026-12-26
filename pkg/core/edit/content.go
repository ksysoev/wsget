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
	// width returns the number of columns of the terminal, or 0 if it is unknown. Without it, the width is unknown too.
	width func() int
	// prompt is shown in the first row before the text. It is empty if the text starts in the first column.
	prompt string
	text   []rune
	// typed is set while symbols are added at the end of the text, to keep pasting a long text fast.
	typed typedEnd
	pos   int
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
	c.text = []rune(text)
	c.pos = len(c.text)

	return output + c.render(c.layout(), 0)
}

// layout returns the layout of the text in the terminal as it is now.
func (c *Content) layout() layout {
	l := layout{start: textWidth([]rune(c.prompt))}
	if c.width != nil {
		l.columns = max(c.width(), 0)
	}

	return l
}

// render returns the output that writes the text from the given position to its end, where it leaves the cursor.
// Everything after that position must be blank on the screen.
func (c *Content) render(l layout, from int) string {
	var output strings.Builder

	at := l.end(c.text[:from])
	isRowFull := false

	for _, r := range c.text[from:] {
		if isRowFull && movesCursor(r) {
			output.WriteString(wrapRow)
		}

		output.WriteRune(r)

		at = l.advance(at, r)

		if movesCursor(r) {
			isRowFull = false
		} else if cellWidth(r) > 0 {
			isRowFull = at.column == 0
		}
	}

	if isRowFull {
		output.WriteString(wrapRow)
	}

	return output.String()
}

// moveTo moves the cursor to the given position and returns the output for that. It works for any text,
// also when it is not plain.
func (c *Content) moveTo(l layout, pos int) string {
	from := l.end(c.text[:c.pos])
	c.pos = pos

	return moveCursor(from, l.end(c.text[:pos]))
}

// redraw replaces the text, which must be the same before the position from, and moves the cursor to pos.
// It returns the output that updates the screen. It works for any text, also when it is not plain.
func (c *Content) redraw(l layout, text []rune, from, pos int) string {
	// A character without a width is in the cell of the one before it, so that one is written again too.
	for from > 0 && (isCombining(c.text, from) || isCombining(text, from)) {
		from--
	}

	var output string

	if from == 0 {
		output = moveCursor(l.end(c.text[:c.pos]), cell{}) + clearBelow + c.prompt
	} else {
		output = c.moveTo(l, from) + clearBelow
	}

	c.text = text
	output += c.render(l, from)
	c.pos = len(text)
	c.typed.isKnown = false

	return output + c.moveTo(l, pos)
}

// appendSymbol adds a symbol at the end of the text, where the cursor is, and returns the output for that.
func (c *Content) appendSymbol(l layout, symbol rune) string {
	if !c.typed.isKnown || c.typed.layout != l {
		c.typed = typedEnd{layout: l, at: l.end(c.text), isKnown: true}
	}

	before := c.typed.at
	c.typed.at = l.advance(before, symbol)
	c.text = append(c.text, symbol)
	c.pos++

	if l.columns == 0 {
		return string(symbol)
	}

	last := c.pos - 1

	switch {
	case !isCombining(c.text, last):
		if cellWidth(symbol) > 0 && c.typed.at.column == 0 {
			return string(symbol) + wrapRow
		}
	case before.column == 0 || cellWidth(symbol) > 0:
		// The cursor may already be in the row after the character that the symbol belongs to,
		// and a terminal joins only the emoji that are written together.
		return c.redraw(l, c.text, last, c.pos)
	}

	return string(symbol)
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

	if l := c.layout(); !l.isPlain(c.text) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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
	if len(c.text) == 0 && c.prompt == "" {
		return ""
	}

	output := c.MoveToEnd()

	for range c.layout().end(c.text).row {
		output += LineClear + ReturnCarriage + LineUp
	}

	output += LineClear + ReturnCarriage + c.prompt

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

	if l := c.layout(); !l.isPlain(c.text) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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
	if !l.isPlain(c.text) || !l.isPlain(text) {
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
	if !l.isPlain(c.text) || !l.isPlain(text) {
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

	if !l.isPlain(buffer) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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

	if l := c.layout(); !l.isPlain(c.text) {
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
