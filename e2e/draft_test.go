//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startClosingServer starts a server that waits until the returned function is called and then behaves like end.
func startClosingServer(t *testing.T, end behaviour) (srv *server, closeConn func()) {
	t.Helper()

	closing, closeConn := context.WithCancel(context.Background())
	t.Cleanup(closeConn)

	srv = startServer(t, func(ctx context.Context, s *server, c *websocket.Conn) {
		select {
		case <-closing.Done():
			end(ctx, s, c)
		case <-ctx.Done():
		}
	})

	return srv, closeConn
}

// readHistory returns the content of a history file in configDir.
func readHistory(t *testing.T, configDir, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(configDir, name))
	require.NoError(t, err)

	return string(data)
}

func TestDraft_ConnectionEndKeepsItForNextSession(t *testing.T) {
	ends := []struct {
		end  behaviour
		name string
		// message is what wsget reports. The rest of the line depends on the system for a dropped connection.
		message  string
		exitCode int
	}{
		{name: "normal close", end: closeWith(websocket.StatusNormalClosure), message: "Connection closed by the server\r\n"},
		{
			name: "close with an error", end: closeWith(websocket.StatusInternalError), exitCode: 1,
			message: errorPrefix + "websocket connection failed: failed to read from WebSocket: connection closed: StatusInternalError",
		},
		{name: "dropped", end: drop, exitCode: 1, message: errorPrefix + "websocket connection failed: "},
	}

	editors := []struct {
		open func(t *testing.T, term *terminal)
		name string
	}{
		{name: "request", open: func(_ *testing.T, _ *terminal) {}},
		{name: "binary request", open: func(t *testing.T, term *terminal) {
			t.Helper()
			term.leaveEditor(t)
			term.open(t, keyCtrlB, binaryPrompt)
		}},
	}

	for _, end := range ends {
		for _, editor := range editors {
			t.Run(end.name+"/"+editor.name, func(t *testing.T) {
				configDir := t.TempDir()
				srv, closeConn := startClosingServer(t, end.end)

				term := startEditorIn(t, configDir, srv.url)
				editor.open(t, term)
				term.typeText(t, "half typed")
				closeConn()

				res := term.wait(t)
				assert.Equal(t, end.exitCode, res.exitCode, res.output())
				assert.Contains(t, res.stdout, end.message)

				next := startEditorIn(t, configDir, startServer(t, echo).url)
				editor.open(t, next)
				next.press(t, keyUp)
				next.waitFor(t, "half typed")
				next.quit(t, keyCtrlC)
			})
		}
	}
}

func TestDraft_ConnectionEndDuringSearchKeepsIt(t *testing.T) {
	configDir := t.TempDir()
	saveRequests(t, configDir, "saved before")

	srv, closeConn := startClosingServer(t, closeWith(websocket.StatusNormalClosure))

	term := startEditorIn(t, configDir, srv.url)
	term.typeText(t, "half typed")
	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, "sav")
	term.waitFor(t, "fuzzy> sav")
	closeConn()
	assertSuccess(t, term.wait(t), "")

	next := startEditorIn(t, configDir, startServer(t, echo).url)
	next.press(t, keyUp)
	next.waitFor(t, "half typed")
	next.press(t, keyUp)
	next.waitFor(t, "saved before")
	next.quit(t, keyCtrlC)
}

func TestDraft_ConnectionEndDropsCommand(t *testing.T) {
	configDir := t.TempDir()
	srv, closeConn := startClosingServer(t, closeWith(websocket.StatusNormalClosure))

	term := startEditorIn(t, configDir, srv.url)
	term.leaveEditor(t)
	term.open(t, keyColon, commandPrompt)
	term.typeText(t, "send half")
	closeConn()
	assertSuccess(t, term.wait(t), "")

	for _, name := range []string{"history", "cmd_history", "history_binary"} {
		assert.Empty(t, readHistory(t, configDir, name), name)
	}
}

func TestDraft_UserEndDropsIt(t *testing.T) {
	press := func(keys string) func(t *testing.T, term *terminal) {
		return func(t *testing.T, term *terminal) {
			t.Helper()
			term.press(t, keys)
		}
	}
	signal := func(sig os.Signal) func(t *testing.T, term *terminal) {
		return func(t *testing.T, term *terminal) {
			t.Helper()
			term.signal(t, sig)
		}
	}

	tests := []struct {
		end  func(t *testing.T, term *terminal)
		name string
	}{
		{name: "Esc", end: func(t *testing.T, term *terminal) {
			t.Helper()
			term.leaveEditor(t)
			term.press(t, keyEsc)
		}},
		{name: "Ctrl+C", end: press(keyCtrlC)},
		{name: "Ctrl+D", end: press(keyCtrlD)},
		{name: "SIGINT", end: signal(syscall.SIGINT)},
		{name: "SIGTERM", end: signal(syscall.SIGTERM)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()

			term := startEditorIn(t, configDir, startServer(t, silent).url)
			term.typeText(t, "half typed")
			tt.end(t, term)
			assertSuccess(t, term.wait(t), "")

			assert.Empty(t, readHistory(t, configDir, "history"))
		})
	}
}
