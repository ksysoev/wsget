//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// saveRequests sends requests in a session of its own, which saves them to the history in configDir when it ends.
func saveRequests(t *testing.T, configDir string, requests ...string) {
	t.Helper()

	srv := startServer(t, echo)
	term := startEditorIn(t, configDir, srv.url)

	for i, request := range requests {
		// The session starts in the request editor.
		if i > 0 {
			term.open(t, keyEnter, requestPrompt)
		}

		term.submit(t, request)
		term.waitForReply(t, request)
	}

	term.quit(t, keyEsc)
}

func TestHistory_UpArrowInNextSession(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "older request", "newer request")

	term := startEditorIn(t, configDir, srv.url)

	term.press(t, keyUp)
	term.waitFor(t, "newer request")
	term.press(t, keyUp)
	term.waitFor(t, "older request")
	term.pressEnter(t)
	term.waitForReply(t, "older request")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("older request")}, srv.messages())
}

func TestHistory_FuzzySearchFindsRequest(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "subscribe trades", "get balance", "list orders")

	term := startEditorIn(t, configDir, srv.url)

	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, "lance")
	term.waitFor(t, "fuzzy> lance")
	term.waitFor(t, "> get balance")

	// The picker erases itself, and the request takes its place in the editor.
	term.press(t, keyEnter)
	term.waitFor(t, "\r\x1b[K\x1b[Jget balance")
	assert.Empty(t, srv.messages(), "the first Enter must not send the request")

	term.pressEnter(t)
	term.waitForReply(t, "get balance")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("get balance")}, srv.messages())
}

func TestHistory_FuzzySearchKeepsSpaces(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	// Without the space in the query, the second request would be the better match.
	saveRequests(t, configDir, "get balance", "getbalance")

	term := startEditorIn(t, configDir, srv.url)

	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, "get balance")
	term.waitFor(t, "fuzzy> get balance")
	term.waitFor(t, "> get balance")
	// The cursor position after the query is saved while the selected match is drawn, and then restored.
	term.waitFor(t, "\rfuzzy> get balance\x1b7")
	term.waitFor(t, "> get balance\x1b[0m\x1b8")

	term.press(t, keyEnter)
	term.waitFor(t, "\r\x1b[K\x1b[Jget balance")
	term.pressEnter(t)
	term.waitForReply(t, "get balance")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("get balance")}, srv.messages())
}

func TestHistory_FuzzySearchShowsNoMatches(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "get balance")

	term := startEditorIn(t, configDir, srv.url)

	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, "zzz")
	term.waitFor(t, "fuzzy> zzz\r\n")

	// The line stays until Enter closes the picker: in between, the cursor only goes back to the end of the query.
	term.press(t, keyEnter)
	term.waitFor(t, "No matches\x1b[0m\x1b[1A\rfuzzy> zzz\r\x1b[K\x1b[J")

	term.quit(t, keyCtrlC)
	assert.Empty(t, srv.messages())
}

func TestHistory_FuzzySearchFitsInTerminalRow(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()
	request := "subscribe trades and orders of every market"

	saveRequests(t, configDir, request)

	term := startEditorIn(t, configDir, srv.url)
	require.NoError(t, pty.Setsize(term.tty, &pty.Winsize{Rows: 24, Cols: 40}))

	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, request)

	// Both lines leave the last column free, so the picker is one row for the query and one for the match.
	// The query shows its end, where the cursor is.
	query := "fuzzy> ..." + request[len(request)-29:]
	term.waitFor(t, query+"\r\n\x1b[7m> subscribe trades and orders of eve...\x1b[0m\x1b[1A\r"+query+"\x1b7")

	// The whole request is selected, not only the part on the screen.
	term.press(t, keyEnter)
	term.waitFor(t, "\r\x1b[K\x1b[J"+request)
	term.pressEnter(t)
	term.waitForReply(t, request)

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text(request)}, srv.messages())
}

func TestHistory_FuzzySearchFitsInTerminalHeight(t *testing.T) {
	const (
		keyDown      = "\x1b[B"
		keyBackspace = "\x7f"
		requests     = 15
		shown        = 7
	)

	srv := startServer(t, echo)
	configDir := t.TempDir()

	saved := make([]string, requests)
	for i := range saved {
		saved[i] = fmt.Sprintf("request %02d", i+1)
	}

	saveRequests(t, configDir, saved...)

	// The newest request comes first, also among the matches of a query that fits all of them equally well.
	slices.Reverse(saved)

	// list is what the search shows under the query: the prompt and the query take two of the ten rows.
	list := "\r\n\x1b[7m> " + saved[0] + "\x1b[0m\r\n"
	for _, request := range saved[1:shown] {
		list += "  " + request + "\r\n"
	}

	// The cursor goes back to the query over exactly the rows that were written, so the terminal has not scrolled.
	list += "\x1b[90m... and 8 more\x1b[0m\x1b[8A\r"

	term := startEditorIn(t, configDir, srv.url)
	require.NoError(t, pty.Setsize(term.tty, &pty.Winsize{Rows: 10, Cols: 40}))

	term.press(t, keyCtrlR)
	term.waitFor(t, "\r\x1b[K\x1b[Jfuzzy> "+list+"fuzzy> ")
	term.press(t, "r")
	term.waitFor(t, "\r\x1b[K\x1b[Jfuzzy> r"+list+"fuzzy> r\x1b7")
	term.press(t, keyBackspace)
	term.waitFor(t, "\r\x1b[K\x1b[Jfuzzy> "+list+"fuzzy> \x1b7")
	term.waitFor(t, "\x1b8")

	// Down stops at the last visible match, and Enter picks it.
	for range shown {
		term.press(t, keyDown)
		term.waitFor(t, "\x1b8")
	}

	term.press(t, keyEnter)
	term.waitFor(t, "\r\x1b[K\x1b[J"+saved[shown-1])
	term.pressEnter(t)
	term.waitForReply(t, saved[shown-1])

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text(saved[shown-1])}, srv.messages())
}

func TestHistory_TabCompletesWord(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "subscribe trades")

	term := startEditorIn(t, configDir, srv.url)
	term.typeText(t, "please subs")
	term.press(t, keyTab)
	term.waitFor(t, "cribe")
	term.pressEnter(t)
	term.waitForReply(t, "please subscribe")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("please subscribe")}, srv.messages())
}

func TestHistory_KeepsRequestsOfConcurrentSessions(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	// Both sessions load the history before either of them saves it.
	first := startEditorIn(t, configDir, srv.url)
	second := startEditorIn(t, configDir, srv.url)

	first.submit(t, "from the first")
	first.waitForReply(t, "from the first")
	second.submit(t, "from the second")
	second.waitForReply(t, "from the second")

	first.quit(t, keyEsc)
	second.quit(t, keyEsc)

	// The session that ended last has the newest request.
	next := startEditorIn(t, configDir, srv.url)
	next.press(t, keyUp)
	next.waitFor(t, "from the second")
	next.press(t, keyUp)
	next.waitFor(t, "from the first")

	next.quit(t, keyCtrlC)
}

func TestHistory_FilesAreForOwnerOnly(t *testing.T) {
	files := []string{"history", "cmd_history", "history_binary"}

	tests := []struct {
		name string
		// existing tells that the files are there before the session, and that other users can read them.
		existing bool
	}{
		{name: "new files"},
		{name: "files others could read", existing: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)
			configDir := t.TempDir()

			if tt.existing {
				for _, name := range files {
					path := filepath.Join(configDir, name)
					require.NoError(t, os.WriteFile(path, nil, 0o600))
					// Unlike the mode of a new file, this one does not depend on the umask.
					require.NoError(t, os.Chmod(path, 0o644))
				}
			}

			// Each editor saves what was typed in it to its own file.
			term := startEditorIn(t, configDir, srv.url)
			term.submit(t, "request")
			term.waitForReply(t, "request")

			term.open(t, keyColon, commandPrompt)
			term.submit(t, "send command")
			term.waitForReply(t, "command")

			term.open(t, keyCtrlB, binaryPrompt)
			term.submit(t, "AAEC")
			term.waitFor(t, "0101 <-")
			term.waitFor(t, "AAEC")

			term.quit(t, keyEsc)

			for _, name := range files {
				info, err := os.Stat(filepath.Join(configDir, name))
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o600), info.Mode(), name)
				assert.NotZero(t, info.Size(), name)
			}
		})
	}
}
