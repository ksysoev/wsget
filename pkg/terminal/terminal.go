// Package terminal keeps text from outside, such as a message from a server, from acting on the terminal that
// shows it: a control character can clear the screen, move the cursor over earlier output or hide text.
package terminal

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-isatty"
)

// IsTerminal reports whether what is written to w goes to a terminal.
// A writer that is not backed by a file descriptor, such as a buffer, is not a terminal.
// The terminals of Cygwin and MSYS on Windows, such as Git Bash, count as terminals too, as they do for the colours.
func IsTerminal(w io.Writer) bool {
	f, ok := w.(interface{ Fd() uintptr })

	return ok && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()))
}

// Fprintf formats its arguments like fmt.Fprintf and writes the text to w. If w is a terminal, the control
// characters in the text are escaped as EscapeControls describes, those in format included.
// It returns an error if the write fails.
func Fprintf(w io.Writer, format string, args ...any) error {
	text := fmt.Sprintf(format, args...)
	if IsTerminal(w) {
		text = EscapeControls(text)
	}

	_, err := io.WriteString(w, text)

	return err
}

// writer passes text on to out, with the control characters escaped if out is a terminal.
type writer struct {
	out io.Writer
}

// NewWriter returns a writer for code that prints to w by itself, such as a library. Everything written to it goes to
// w as Fprintf would write it: if w is a terminal, the control characters are escaped as EscapeControls describes.
// Every write is escaped on its own, so a character or a line ending must not be split between two writes.
func NewWriter(w io.Writer) io.Writer {
	return writer{out: w}
}

// Write writes p to the underlying writer. It returns the length of p, and not of the escaped text, if all of it is
// written, and 0 and an error if the write fails.
func (w writer) Write(p []byte) (int, error) {
	if err := Fprintf(w.out, "%s", p); err != nil {
		return 0, err
	}

	return len(p), nil
}

// EscapeControls returns s with its control characters, U+0000 to U+001F and U+007F to U+009F, written as \u and
// four hex digits. Newlines, tabs and a carriage return before a newline are kept. A carriage return on its own is
// escaped, because the text after it can overwrite the line.
// A byte from 0x80 to 0x9f that is not a part of valid UTF-8 is escaped too: a terminal that does not use UTF-8
// takes it for the control character with that number. Everything else is kept, other invalid UTF-8 included.
func EscapeControls(s string) string {
	var escaped strings.Builder

	escaped.Grow(len(s))

	for i := 0; i < len(s); {
		char, size := utf8.DecodeRuneInString(s[i:])
		if char == utf8.RuneError && size == 1 {
			char = rune(s[i])
		}

		next := i + size

		if unicode.IsControl(char) && !isLayout(char, s[next:]) {
			_, _ = fmt.Fprintf(&escaped, `\u%04x`, char)
		} else {
			escaped.WriteString(s[i:next])
		}

		i = next
	}

	return escaped.String()
}

// isLayout reports whether char, which is followed by rest, only breaks or indents lines.
func isLayout(char rune, rest string) bool {
	return char == '\n' || char == '\t' || char == '\r' && strings.HasPrefix(rest, "\n")
}
