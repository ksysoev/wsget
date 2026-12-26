//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// xtermTerm is a terminal that wsget has built-in keys for. They have no "ESC [ 1 ~", which tmux sends for Home.
const xtermTerm = "TERM=xterm-256color"

// The bytes a terminal sends for more special keys.
const (
	keyAltB     = "\x1bb"
	keyShiftTab = "\x1b[Z"
	keyTmuxHome = "\x1b[1~"
	keyTmuxEnd  = "\x1b[4~"
	// Alt+Right in terminals that send Esc before the key.
	keyEscRight = "\x1b\x1b[C"
)

// What a terminal sends for keys while the kitty keyboard protocol or the modifyOtherKeys mode of xterm is on.
const (
	keyKittyEsc   = "\x1b[27u"
	keyKittyCtrlC = "\x1b[99;5u"
	keyKittyCtrlR = "\x1b[114;5u"
	keyKittyCtrlS = "\x1b[115;5u"
	keyKittyAltB  = "\x1b[98;3u"
	keyXtermCtrlC = "\x1b[27;5;99~"
)

func TestKeys_AltShortcutsArriveTogether(t *testing.T) {
	const words = 200

	long := strings.TrimSpace(strings.Repeat("ab ", words))

	tests := []struct {
		name string
		text string
		keys string
		want string
	}{
		{name: "four", text: "one two three four five", keys: strings.Repeat(keyAltB, 4) + "X", want: "one Xtwo three four five"},
		// The reads of wsget are shorter than the burst, and they end in the middle of a shortcut.
		{name: "long burst", text: long, keys: strings.Repeat(keyAltB, words) + "X", want: "X" + long},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			term := startEditor(t, srv.url, xtermTerm)
			term.press(t, tt.text+tt.keys)
			term.waitFor(t, "X")
			term.pressEnter(t)
			term.waitFor(t, "<-")

			term.quit(t, keyEsc)
			assert.Equal(t, []message{text(tt.want)}, srv.messages())
		})
	}
}

// TestKeys_EditByWord presses the shortcuts that edit by word, in the forms that terminals usually send.
func TestKeys_EditByWord(t *testing.T) {
	tests := []struct {
		name string
		keys string
		want string
	}{
		{name: "Alt+Backspace with DEL", keys: "\x1b\x7f", want: "one two X"},
		{name: "Alt+Backspace with BS", keys: "\x1b\b", want: "one two X"},
		{name: "Alt+Left", keys: "\x1b[1;3D", want: "one two Xthree"},
		{name: "Alt+Left as Esc and Left", keys: "\x1b\x1b[D", want: "one two Xthree"},
		{name: "Alt+Right", keys: keyTmuxHome + "\x1b[1;3C", want: "one Xtwo three"},
		{name: "Alt+Right as Esc and Right", keys: keyTmuxHome + keyEscRight, want: "one Xtwo three"},
		{name: "Alt+Delete", keys: keyTmuxHome + "\x1b[3;3~", want: "Xtwo three"},
		{name: "Alt+Delete as Esc and Delete", keys: keyTmuxHome + "\x1b\x1b[3~", want: "Xtwo three"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			term := startEditor(t, srv.url, xtermTerm)
			term.typeText(t, "one two three")
			term.press(t, tt.keys+"X")
			term.waitFor(t, "X")
			term.pressEnter(t)
			term.waitFor(t, "<-")

			term.quit(t, keyEsc)
			assert.Equal(t, []message{text(tt.want)}, srv.messages())
		})
	}
}

func TestKeys_ControlKeyArrivesWithAltShortcut(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url, xtermTerm)
	term.leaveEditor(t)

	term.open(t, keyAltB+keyEnter, requestPrompt)
	term.quit(t, keyAltB+keyCtrlC)
}

// TestKeys_UnusedKeysDoNothing presses keys that have no use in a mode, and then checks that the mode goes on.
func TestKeys_UnusedKeysDoNothing(t *testing.T) {
	tests := []struct {
		name string
		keys string
		// moves tells that the editor has a use for the keys: they leave the cursor at the end of the text.
		moves bool
	}{
		{name: "Shift+Tab", keys: keyShiftTab},
		{name: "Ctrl+Left", keys: "\x1b[1;5D"},
		{name: "Alt with a character", keys: "\x1bx"},
		{name: "Ctrl+Space", keys: "\x00"},
		{name: "Ctrl+Shift+C in kitty", keys: "\x1b[99;6u"},
		{name: "Ctrl+Y in xterm with modifyOtherKeys", keys: "\x1b[27;5;121~"},
		{name: "released Ctrl+C in kitty", keys: "\x1b[99;5:3u"},
		{name: "Home and End in tmux", keys: keyTmuxHome + keyTmuxEnd, moves: true},
		{name: "Alt+Right", keys: keyEscRight, moves: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)
			configDir := t.TempDir()

			saveRequests(t, configDir, "get trades", "HA")

			term := startEditor(t, srv.url, "WSGET_CONFIG_DIR="+configDir, xtermTerm)

			// The character after the keys could be taken for the last one of a special key.
			term.typeText(t, "abc")
			term.press(t, tt.keys+"A")

			if !tt.moves {
				term.waitFor(t, "A")
			}

			term.typeText(t, "d")
			term.pressEnter(t)
			term.waitForReply(t, "abcAd")

			term.press(t, tt.keys)
			term.open(t, keyEnter, requestPrompt)

			term.press(t, keyCtrlR)
			term.waitFor(t, "fuzzy> ")
			term.press(t, tt.keys+"H")
			term.waitFor(t, "> HA")
			term.press(t, keyEnter)
			term.waitFor(t, "\r\x1b[K\x1b[JHA")
			term.pressEnter(t)
			term.waitForReply(t, "HA")

			term.quit(t, keyEsc)
			assert.Equal(t, []message{text("abcAd"), text("HA")}, srv.messages())
		})
	}
}

// TestKeys_ExtendedCtrlCEndsSession presses Ctrl+C as a terminal sends it in an extended keyboard mode.
func TestKeys_ExtendedCtrlCEndsSession(t *testing.T) {
	forms := []struct {
		name string
		key  string
	}{
		{name: "kitty", key: keyKittyCtrlC},
		{name: "kitty with Num Lock", key: "\x1b[99;133u"},
		{name: "xterm", key: keyXtermCtrlC},
	}

	places := []struct {
		leave func(t *testing.T, term *terminal)
		name  string
	}{
		{name: "connection mode", leave: func(t *testing.T, term *terminal) {
			t.Helper()
			term.press(t, keyKittyEsc)
			term.waitFor(t, hideCursor)
		}},
		{name: "request editor", leave: func(_ *testing.T, _ *terminal) {}},
	}

	for _, form := range forms {
		for _, place := range places {
			t.Run(form.name+" in "+place.name, func(t *testing.T) {
				srv := startServer(t, silent)

				term := startEditor(t, srv.url, xtermTerm)
				place.leave(t, term)

				term.assertUsable(t, term.quit(t, form.key))
				assert.Empty(t, srv.messages())
			})
		}
	}
}

func TestKeys_ExtendedShortcutsInEditorAndSearch(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url, xtermTerm)

	// Both keys close only the search, and the editor goes on.
	for _, key := range []string{keyXtermCtrlC, keyKittyEsc} {
		term.press(t, keyKittyCtrlR)
		term.waitFor(t, "fuzzy> ")
		term.waitFor(t, "No matches")
		term.press(t, key)
		term.waitFor(t, "\r\x1b[K\x1b[J")
	}

	term.press(t, "one two"+keyKittyAltB+"X")
	term.waitFor(t, "X")
	term.press(t, keyKittyCtrlS)
	term.waitFor(t, "<-")

	term.quit(t, keyKittyEsc)
	assert.Equal(t, []message{text("one Xtwo")}, srv.messages())
}
