//go:build e2e

package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

// The copy of a message that -o writes to a terminal must not act on it either.
func TestControls_OutputFileIsTerminal(t *testing.T) {
	for _, path := range []string{"/dev/stdout", "/dev/tty"} {
		t.Run(path, func(t *testing.T) {
			srv := startServer(t, echo)
			script := writeScript(t,
				`"send a\e[2Jb\tc\nd"`,
				"wait 5",
				`"send {\"k\\u009b2J\":\"\\u001b[2J\\u009b\"}"`,
				"wait 5",
				"exit",
			)

			term := startTerminal(t, nil, srv.url, "--no-input", "-i", script, "-o", path)
			res := term.wait(t)

			require.Equal(t, 0, res.exitCode, res.output())
			assert.Equal(t, []message{
				text("a" + clearScreen + "b\tc\nd"),
				text(`{"k\u009b2J":"\u001b[2J\u009b"}`),
			}, srv.messages())

			// The request and the response, each shown as a message and as the copy, which ends with an empty line.
			assert.Equal(t, 4, strings.Count(res.stdout, `a\u001b[2Jb`+"\tc\r\nd"))
			assert.Equal(t, 2, strings.Count(res.stdout, `a\u001b[2Jb`+"\tc\r\nd\r\n\r\n"))
			assert.Equal(t, 2, strings.Count(res.stdout, `"k\u009b2J": `))
			assert.Equal(t, 2, strings.Count(res.stdout, `{"k\u009b2J":"\u001b[2J\u009b"}`+"\r\n\r\n"))
			assert.NotContains(t, res.stdout, clearScreen)
			assert.NotContains(t, res.stdout, "\u009b")
		})
	}
}

func TestControls_OutputFileIsPipe(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS does not let wsget open /dev/stdout for reading and writing when it is a pipe")
	}

	const raw = "a" + clearScreen + "b\rc\x00\u009b"

	srv := startServer(t, push(text(raw), text("{\"k\u009b2Jx\":\"\u009b2J\"}")))

	res := runWsget(t, srv.url, "-o", "/dev/stdout")

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, "<-\n"+raw+"\n"+raw+"\n\n"+
		"<-\n{\n  \"k\\u009b2Jx\": \"\\u009b2J\"\n}\n{\"k\u009b2Jx\":\"\u009b2J\"}\n\n", res.stdout)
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

func TestControls_InvalidCommand(t *testing.T) {
	const (
		raw     = `\e[2J\e]0;owned\a`
		escaped = `\u001b[2J\u001b]0;owned\u0007`
	)

	srv := startServer(t, echo)
	configDir := t.TempDir()

	macros := []struct{ name, command, reason string }{
		{name: "greet", command: raw, reason: "unknown command: " + escaped},
		{name: "again", command: "repeat " + raw + " exit", reason: "invalid repeat times: " + escaped},
		{name: "pause", command: "sleep " + raw, reason: "invalid sleep duration: " + escaped},
		{name: "await", command: "wait " + raw, reason: "invalid timeout: " + escaped},
		{name: "lines", command: `a\n\tb`, reason: "unknown command: a\r\n\tb"},
	}

	for _, macro := range macros {
		writeMacro(t, configDir, macro.name+".yaml", macroFile(serverDomain, macro.name, `"`+macro.command+`"`))
	}

	term := startEditorIn(t, configDir, srv.url)
	term.leaveEditor(t)

	for _, macro := range macros {
		term.open(t, keyColon, commandPrompt)
		term.submit(t, macro.name)
		term.waitFor(t, "\x1b[31mInvalid command: "+macro.name+
			" (failed to get executer for macro \""+macro.name+"\": "+macro.reason+")\r\n\x1b[0m")
	}

	term.open(t, keyColon, commandPrompt)
	term.press(t, "x\u009b2J")
	term.waitFor(t, `x\u009b2J`)
	term.pressEnter(t)
	term.waitFor(t, `Invalid command: x\u009b2J (unknown command: x\u009b2J)`)

	term.open(t, keyEnter, requestPrompt)
	term.submit(t, "hello")
	term.waitForReply(t, "hello")
	term.quit(t, keyEsc)

	assert.Equal(t, []message{text("hello")}, srv.messages())
	assert.NotContains(t, term.stdout.String(), clearScreen)
	assert.NotContains(t, term.stdout.String(), "\x1b]0;")
	assert.NotContains(t, term.stdout.String(), "\a")
	assert.NotContains(t, term.stdout.String(), "\u009b")
}

func TestControls_InvalidBinaryRequest(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.leaveEditor(t)

	term.open(t, keyCtrlB, binaryPrompt)
	term.press(t, "x\u009b2J")
	term.waitFor(t, `x\u009b2J`)
	term.pressEnter(t)
	term.waitFor(t, "\x1b[31m"+`Invalid binary request: x\u009b2J (invalid base64: `)
	term.quit(t, keyEsc)

	assert.Empty(t, srv.messages())
	assert.NotContains(t, term.stdout.String(), "\u009b")
}

// assertErrorControls checks how the command error of wsget with args is printed: escaped in a terminal and raw in a
// pipe. In both the exit code is 1, and the error and the usage text are printed once.
func assertErrorControls(t *testing.T, configDir, raw, escaped string, args ...string) {
	t.Helper()

	term := startTerminal(t, []string{"WSGET_CONFIG_DIR=" + configDir}, args...)
	res := term.wait(t)

	assert.Equal(t, 1, res.exitCode, res.output())
	assert.Contains(t, res.stdout, escaped, res.output())
	assert.NotContains(t, res.stdout, "\x1b")
	assert.NotContains(t, res.stdout, "\a")
	assert.Equal(t, 1, strings.Count(res.stdout, errorPrefix), res.output())
	assert.Equal(t, 1, strings.Count(res.stdout, usageHeader), res.output())

	res = runWsgetIn(t, configDir, args...)

	assertFailure(t, res, raw)
	assert.Equal(t, 1, strings.Count(res.stderr, usageHeader), res.output())
}

func TestControls_FailedDownload(t *testing.T) {
	// An ESC in a macro file is written as an escape, because YAML does not allow the character itself.
	valid := macroFile(serverDomain, "greet", "send hello")

	tests := []struct {
		name     string
		response string
		raw      string
		escaped  string
	}{
		{
			name:     "status",
			response: "HTTP/1.1 404 " + clearScreen + "\x1b]0;owned\a\r\nContent-Length: 0\r\n\r\n",
			raw:      "Error: fail to download macro: 404 " + clearScreen + "\x1b]0;owned\a\n",
			escaped:  `Error: fail to download macro: 404 \u001b[2J\u001b]0;owned\u0007` + "\r\n",
		},
		{
			name:     "unsupported version",
			response: okResponse(strings.Replace(valid, `version: "1"`, `version: "\e[2J\n\t2"`, 1)),
			raw:      "unsupported macro version: " + clearScreen + "\n\t2\n",
			escaped:  `unsupported macro version: \u001b[2J` + "\r\n\t2\r\n",
		},
		{
			name:     "empty macro",
			response: okResponse(strings.Replace(valid, "macro:\n", "macro:\n  \"\\e[2J\": []\n", 1)),
			raw:      "empty macro: " + clearScreen + "\n",
			escaped:  `empty macro: \u001b[2J` + "\r\n",
		},
		{
			// The YAML library quotes the name itself, so it is the same in a pipe.
			name:     "duplicate macro",
			response: okResponse(valid + "  \"\\e[2J\": [exit]\n  \"\\e[2J\": [exit]\n"),
			raw:      `mapping key "\x1b[2J" already defined`,
			escaped:  `mapping key "\x1b[2J" already defined`,
		},
		{
			name:     "invalid value in YAML",
			response: okResponse(strings.Replace(valid, "macro:\n", "macro:\n  other: \"\\e[2J\"\n", 1)),
			raw:      "cannot unmarshal !!str `" + clearScreen + "` into",
			escaped:  "cannot unmarshal !!str `\\u001b[2J` into",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := "http" + strings.TrimPrefix(rawResponse(t, tt.response), "ws")

			assertErrorControls(t, t.TempDir(), tt.raw, tt.escaped, "download", url)
		})
	}
}

func TestControls_MacroFileNotLoaded(t *testing.T) {
	configDir := t.TempDir()
	writeMacro(t, configDir, "broken.yaml",
		strings.Replace(macroFile(serverDomain, "greet", "send hello"), `version: "1"`, `version: "\e[2J"`, 1))

	srv := startServer(t, echo)

	assertErrorControls(t, configDir,
		"unsupported macro version: "+clearScreen+"\n", `unsupported macro version: \u001b[2J`+"\r\n", srv.url)
}

// okResponse returns an HTTP response with body, for rawResponse.
func okResponse(body string) string {
	return "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n" + body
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
