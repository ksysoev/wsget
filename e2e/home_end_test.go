//go:build e2e

package e2e

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHomeEnd_MoveInRequestEditor(t *testing.T) {
	tests := []struct {
		name string
		term string
		home string
		end  string
	}{
		{name: "xterm", term: xtermTerm, home: "\x1b[H", end: "\x1b[F"},
		{name: "xterm in tmux", term: xtermTerm, home: keyTmuxHome, end: keyTmuxEnd},
		{name: "no terminfo entry", term: "TERM=" + unknownTerm, home: "\x1b[H", end: "\x1b[F"},
		{name: "no terminfo entry in tmux", term: "TERM=" + unknownTerm, home: keyTmuxHome, end: keyTmuxEnd},
		{name: "screen", term: screenTerm, home: keyTmuxHome, end: keyTmuxEnd},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			term := startEditor(t, srv.url, tt.term)
			term.typeText(t, "abc")
			term.press(t, tt.home)
			term.waitFor(t, "\b\b\b")
			term.press(t, "X")
			term.waitFor(t, "Xabc\rX")
			term.press(t, tt.end)
			term.waitFor(t, "abc")
			term.typeText(t, "Y")
			term.pressEnter(t)
			term.waitForReply(t, "XabcY")

			term.quit(t, keyEsc)
			assert.Equal(t, []message{text("XabcY")}, srv.messages())
		})
	}
}
