package edit

import (
	"io"

	"golang.org/x/term"
	"golang.org/x/text/width"
)

const ellipsis = "..."

// terminalWidth returns the number of columns of the terminal that w writes to.
// It returns 0 if w is not a terminal or its width is unknown.
func terminalWidth(w io.Writer) int {
	columns, _ := terminalSize(w)

	return columns
}

// terminalSize returns the number of columns and rows of the terminal that w writes to.
// It returns zeros if w is not a terminal or its size is unknown.
func terminalSize(w io.Writer) (columns, rows int) {
	f, ok := w.(interface{ Fd() uintptr })
	if !ok {
		return 0, 0
	}

	columns, rows, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0, 0
	}

	return columns, rows
}

// runeWidth returns the number of terminal columns r takes: 2 for wide characters, such as CJK and emoji,
// and 1 for the others. Characters that only modify the previous one count too, so the width of a text
// is never too low because of them.
func runeWidth(r rune) int {
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2 //nolint:mnd // two columns
	default:
		return 1
	}
}

// textWidth returns the number of terminal columns the runes take.
func textWidth(runes []rune) int {
	total := 0
	for _, r := range runes {
		total += runeWidth(r)
	}

	return total
}

// cutEnd returns text, or, if it takes more than columns, its beginning that fits together with an ellipsis.
func cutEnd(text string, columns int) string {
	runes := []rune(text)
	if textWidth(runes) <= columns {
		return text
	}

	tail := ellipsisFor(columns)
	columns -= len(tail)

	end := 0
	for ; end < len(runes); end++ {
		columns -= runeWidth(runes[end])
		if columns < 0 {
			break
		}
	}

	return string(runes[:end]) + tail
}

// cutStart returns text, or, if it takes more than columns, its end that fits together with an ellipsis.
func cutStart(text string, columns int) string {
	runes := []rune(text)
	if textWidth(runes) <= columns {
		return text
	}

	head := ellipsisFor(columns)
	columns -= len(head)

	start := len(runes)
	for ; start > 0; start-- {
		columns -= runeWidth(runes[start-1])
		if columns < 0 {
			break
		}
	}

	return head + string(runes[start:])
}

// ellipsisFor returns the ellipsis, or nothing if it would leave no room for text in columns.
func ellipsisFor(columns int) string {
	if columns <= len(ellipsis) {
		return ""
	}

	return ellipsis
}
