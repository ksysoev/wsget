//go:build e2e

package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearScreen is the code that clears the screen of a terminal.
const clearScreen = "\x1b[2J"

func TestControls_EscapedInTerminal(t *testing.T) {
	srv := startServer(t, push(
		text("a"+clearScreen+"b"),
		text("one\r\ntwo\té 日本 👩"),
		text("{\"k\u009b2Jx\":\"\u009b2J\"}"),
	))
	path := filepath.Join(t.TempDir(), "output.txt")

	term := startTerminal(t, nil, srv.url, "--no-input", "-o", path)
	res := term.wait(t)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Contains(t, res.stdout, `a\u001b[2Jb`)
	// The terminal adds a carriage return of its own before every newline.
	assert.Contains(t, res.stdout, "one\r\r\ntwo\té 日本 👩")
	assert.Contains(t, res.stdout, `"k\u009b2Jx": `)
	assert.Contains(t, res.stdout, `"\u009b2J"`)
	assert.Contains(t, res.stdout, "\x1b[36m", "the colours of wsget must stay")
	assert.NotContains(t, res.stdout, clearScreen)
	assert.NotContains(t, res.stdout, "\u009b")

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "a"+clearScreen+"b\n\none\r\ntwo\té 日本 👩\n\n{\"k\u009b2Jx\":\"\u009b2J\"}\n\n", string(content))
}

func TestControls_TextKeptInPipe(t *testing.T) {
	const raw = "a" + clearScreen + "b\rc\x00\u009b"

	srv := startServer(t, push(text(raw), text("{\"k\u009b2Jx\":\"\u009b2J\"}")))

	res := runWsget(t, srv.url)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, "<-\n"+raw+"\n<-\n{\n  \"k\\u009b2Jx\": \"\\u009b2J\"\n}\n", res.stdout)
}

func TestControls_CloseReason(t *testing.T) {
	srv := startServer(t, closeWithReason(websocket.StatusPolicyViolation, "no"+clearScreen))

	term := startTerminal(t, nil, srv.url, "--no-input")
	res := term.wait(t)

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stdout, `StatusPolicyViolation no\u001b[2J`)
	assert.NotContains(t, res.stdout, clearScreen)

	res = runWsget(t, srv.url)

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stderr, "StatusPolicyViolation no"+clearScreen+"\n")
}

func TestControls_VerboseResponse(t *testing.T) {
	// The HTTP client refuses ESC in a header, but not the one-character form of "ESC [".
	url := rawResponse(t, "HTTP/1.1 403 No"+clearScreen+"\r\nX-Note: a\u009b2J\r\nContent-Length: 0\r\n\r\n")

	term := startTerminal(t, nil, url, "--no-input", "-v")
	res := term.wait(t)

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stdout, `< HTTP/1.1 403 No\u001b[2J`)
	assert.Contains(t, res.stdout, `< X-Note: a\u009b2J`)
	assert.Contains(t, res.stdout, "\x1b[33m", "the colours of wsget must stay")
	assert.NotContains(t, res.stdout, clearScreen)
	assert.NotContains(t, res.stdout, "\u009b")

	res = runWsget(t, url, "-v")

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stdout, "< HTTP/1.1 403 No"+clearScreen+"\n")
	assert.Contains(t, res.stdout, "< X-Note: a\u009b2J\n")
}

func TestControls_EscapedInEditor(t *testing.T) {
	const raw = "a" + clearScreen + "b\u009b2Jc"

	srv := startServer(t, echo)
	configDir := t.TempDir()

	writeMacro(t, configDir, "draft.yaml", macroFile(serverDomain, "draft", `"edit a\e[2Jb\u009b2Jc"`))

	term := startEditorIn(t, configDir, srv.url)
	term.leaveEditor(t)
	term.open(t, keyColon, commandPrompt)
	term.submit(t, "draft")
	term.waitFor(t, `a\u001b[2Jb\u009b2Jc`)

	// One key goes over the whole escape: to the "c" and over "J", "2" and U+009B.
	term.press(t, strings.Repeat("\x1b[D", 4))
	term.waitFor(t, "\r\x1b[11C")

	term.pressEnter(t)
	term.waitForReply(t, `a\u001b[2Jb\u009b2Jc`)
	term.quit(t, keyEsc)

	assert.Equal(t, []message{text(raw)}, srv.messages())
	assert.NotContains(t, term.stdout.String(), clearScreen)
	assert.NotContains(t, term.stdout.String(), "\u009b")
}

// rawResponse starts an HTTP server that answers every request with response, byte for byte, and returns its
// WebSocket URL.
func rawResponse(t *testing.T, response string) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("server failed to take over the connection: %v", err)

			return
		}

		defer func() { _ = conn.Close() }()

		if _, err := conn.Write([]byte(response)); err != nil {
			t.Errorf("server failed to respond: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	return webSocketURL(srv)
}
