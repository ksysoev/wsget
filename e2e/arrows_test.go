//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The codes that turn application mode for the arrow keys on and off.
const (
	applicationKeysOn  = "\x1b[?1h"
	applicationKeysOff = "\x1b[?1l"
)

// The bytes a terminal sends for the arrow keys in application mode.
const (
	keyAppUp    = "\x1bOA"
	keyAppDown  = "\x1bOB"
	keyAppRight = "\x1bOC"
	keyAppLeft  = "\x1bOD"
)

// screenTerm is a terminal whose arrow keys wsget knows only in application mode, also without a terminfo entry.
const screenTerm = "TERM=screen-256color"

func TestArrows_ScreenUsesApplicationMode(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "older", "newer")

	term := startEditor(t, srv.url, "WSGET_CONFIG_DIR="+configDir, screenTerm)
	require.Contains(t, term.stdout.String(), applicationKeysOn)

	term.press(t, keyAppUp)
	term.waitFor(t, "newer")
	term.press(t, keyAppUp)
	term.waitFor(t, "older")
	term.press(t, keyAppDown)
	term.waitFor(t, "newer")
	term.press(t, keyAppLeft)
	term.waitFor(t, "\b")
	term.press(t, "X")
	term.waitFor(t, "X")
	term.pressEnter(t)
	term.waitForReply(t, "neweXr")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("neweXr")}, srv.messages())

	output := term.stdout.String()
	assert.Greater(t, strings.LastIndex(output, applicationKeysOff), strings.LastIndex(output, applicationKeysOn),
		"the mode must be off after the session")
}

func TestArrows_ScreenMovesInFuzzySearch(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "get orders", "get trades")

	term := startEditor(t, srv.url, "WSGET_CONFIG_DIR="+configDir, screenTerm)

	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, "get")
	term.waitFor(t, "\x1b[7m> get trades")
	term.press(t, keyAppDown)
	term.waitFor(t, "\x1b[7m> get orders")
	term.press(t, keyEnter)
	term.waitFor(t, "\r\x1b[K\x1b[Jget orders")

	term.quit(t, keyCtrlC)
}

func TestArrows_TerminfoEntryAsksForApplicationMode(t *testing.T) {
	dir := writeTerminfo(t, applicationKeys)

	tests := []struct {
		name string
		env  []string
	}{
		{name: "in TERMINFO", env: []string{"TERMINFO=" + dir}},
		{name: "outside TERMINFO", env: []string{"TERMINFO=" + t.TempDir(), "TERMINFO_DIRS=" + dir}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			term := startEditor(t, srv.url, append(tt.env, "TERM="+unknownTerm)...)
			require.Contains(t, term.stdout.String(), applicationKeysOn)

			term.typeText(t, "abc")
			term.press(t, keyAppLeft)
			term.waitFor(t, "\b")
			term.press(t, "X")
			term.waitFor(t, "X")
			term.pressEnter(t)
			term.waitForReply(t, "abXc")

			term.quit(t, keyEsc)
			assert.Equal(t, []message{text("abXc")}, srv.messages())

			output := term.stdout.String()
			assert.Greater(t, strings.LastIndex(output, applicationKeysOff), strings.LastIndex(output, applicationKeysOn),
				"the mode must be off after the session")
		})
	}
}

func TestArrows_ModeIsOffAfterKeyboardFails(t *testing.T) {
	srv := startHangingServer(t)
	dir := writeTerminfo(t, applicationKeys)
	breakTerminfo(t, dir)

	term := startTerminal(t, []string{"TERM=" + unknownTerm, "TERMINFO=" + dir, "TERMINFO_DIRS="}, srv.url)
	res := term.wait(t)

	assert.Equal(t, 1, res.exitCode, res.output())
	assert.Contains(t, res.stdout, applicationKeysOn+applicationKeysOff+"Error: keyboard input failed: ")
}

func TestArrows_XtermKeepsNormalMode(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.quit(t, keyCtrlC)

	assert.NotContains(t, term.stdout.String(), applicationKeysOn)
	assert.NotContains(t, term.stdout.String(), applicationKeysOff)
}
