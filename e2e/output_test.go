//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// closeNotice is what wsget writes to stderr when the server closes the connection normally.
const closeNotice = "Connection closed by the server\n"

// writeOldOutput creates an output file with the capture of an earlier run and returns its path.
func writeOldOutput(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "output.txt")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestListen_PrintsMessagesUntilServerCloses(t *testing.T) {
	srv := startServer(t, push(
		text("plain text"),
		text(`{"id":1,"tags":["a",null],"ok":true}`),
		binary("\x00\x01\x02\xff"),
		text("last"),
	))

	res := runWsget(t, srv.url)

	assert.Equal(t, 0, res.exitCode)
	assert.Equal(t, "<-\nplain text\n"+
		"<-\n{\n  \"id\": 1,\n  \"ok\": true,\n  \"tags\": [\n    \"a\",\n    null\n  ]\n}\n"+
		"0101 <-\nAAEC/w==\n"+
		"<-\nlast\n", res.stdout)
	assert.Equal(t, closeNotice, res.stderr)
}

func TestOutputFile_HoldsRequestsAndResponses(t *testing.T) {
	srv := startServer(t, echo)
	// Longer than the new content, so a file that is written over but not emptied is noticed.
	path := writeOldOutput(t, strings.Repeat("old capture\n", 100))

	script := writeScript(t,
		"send plain text",
		"wait 5",
		`'send { "id": 1, "tags": ["a", "b"] }'`,
		"wait 5",
		"sendbin AAEC/w==",
		"wait 5",
		"exit",
	)

	res := runWsget(t, srv.url, "-i", script, "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "plain text\n\nplain text\n\n"+
		`{"id":1,"tags":["a","b"]}`+"\n\n"+`{"id":1,"tags":["a","b"]}`+"\n\n"+
		"AAEC/w==\n\nAAEC/w==\n\n", string(content))
}

func TestBinaryMessage_KeptWhenBase64LooksLikeJSON(t *testing.T) {
	srv := startServer(t, echo)
	path := filepath.Join(t.TempDir(), "output.txt")

	// 1e10 is the base64 text of three bytes, and also a JSON number.
	script := writeScript(t, "sendbin 1e10", "wait 5", "exit")

	res := runWsget(t, srv.url, "-i", script, "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, []message{binary("\xd5\xed\x74")}, srv.messages())
	assert.Equal(t, "0101 ->\n1e10\n0101 <-\n1e10\n", res.stdout)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "1e10\n\n1e10\n\n", string(content))
}

func TestJSONMessage_KeepsLargeNumbers(t *testing.T) {
	srv := startServer(t, echo)
	path := filepath.Join(t.TempDir(), "output.txt")

	// Neither number can be held by a float64.
	const msg = `{"id":12345678901234567890,"n":10000000000000001}`

	script := writeScript(t, "send "+msg, "wait 5", "exit")

	res := runWsget(t, srv.url, "-i", script, "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, []message{text(msg)}, srv.messages())

	const printed = "{\n  \"id\": 12345678901234567890,\n  \"n\": 10000000000000001\n}\n"
	assert.Equal(t, "->\n"+printed+"<-\n"+printed, res.stdout)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, msg+"\n\n"+msg+"\n\n", string(content))
}

func TestJSONMessage_EscapesKeys(t *testing.T) {
	srv := startServer(t, echo)
	path := filepath.Join(t.TempDir(), "output.txt")

	const msg = `{"a\\b":{"k\"x":1}}`

	script := writeScript(t, "send "+msg, "wait 5", "exit")

	res := runWsget(t, srv.url, "-i", script, "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, []message{text(msg)}, srv.messages())

	const printed = "{\n  \"a\\\\b\": {\n    \"k\\\"x\": 1\n  }\n}\n"
	assert.Equal(t, "->\n"+printed+"<-\n"+printed, res.stdout)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, msg+"\n\n"+msg+"\n\n", string(content))
}

func TestOutputFile_KeptWhenConnectionFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)

	path := writeOldOutput(t, "old capture\n")

	res := runWsget(t, "ws"+strings.TrimPrefix(srv.URL, "http"), "-r", "hello", "-w", "5", "-o", path)

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stderr, "Error: ")

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "old capture\n", string(content))
}

// openStream opens a file the way a shell does for a redirection: with os.O_APPEND for >> and os.O_TRUNC for >.
func openStream(t *testing.T, path string, mode int) *os.File {
	t.Helper()

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|mode, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	return f
}

// runRedirected is runWsget with stdout and stderr redirected to files. A stream that is nil is not redirected.
func runRedirected(t *testing.T, stdout, stderr *os.File, args ...string) result {
	t.Helper()

	p := newProcess(t, t.TempDir(), args...)
	p.cmd.Stdout = &p.stdout
	p.cmd.Stderr = &p.stderr

	if stdout != nil {
		p.cmd.Stdout = stdout
	}

	if stderr != nil {
		p.cmd.Stderr = stderr
	}

	require.NoError(t, p.cmd.Start())
	p.watch(t, p.cmd.Wait)

	return p.wait(t)
}

// readOutput returns the content of an output file.
func readOutput(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(content)
}

func TestOutputFile_SameAsAppendedStdout(t *testing.T) {
	const previous = "old log\n"

	tests := []struct {
		// output returns the path for -o that names the log.
		output func(t *testing.T, log string) string
		name   string
	}{
		{name: "dev stdout", output: func(*testing.T, string) string { return "/dev/stdout" }},
		{name: "same path", output: func(_ *testing.T, log string) string { return log }},
		{name: "symbolic link", output: func(t *testing.T, log string) string {
			t.Helper()

			link := filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(log, link))

			return link
		}},
		{name: "hard link", output: func(t *testing.T, log string) string {
			t.Helper()

			link := log + ".link"
			require.NoError(t, os.Link(log, link))

			return link
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, push(text("one"), text("two")))
			log := writeOldOutput(t, previous)

			res := runRedirected(t, openStream(t, log, os.O_APPEND), nil, srv.url, "-o", tt.output(t, log))

			require.Equal(t, 0, res.exitCode, res.output())
			assert.Equal(t, previous+"<-\none\none\n\n<-\ntwo\ntwo\n\n", readOutput(t, log))
		})
	}
}

func TestOutputFile_SameAsStdoutKeepsHandshake(t *testing.T) {
	srv := startServer(t, push(text("one")))
	path := writeOldOutput(t, "old log\n")

	res := runRedirected(t, openStream(t, path, os.O_TRUNC), nil, srv.url, "-v", "-o", "/dev/stdout")

	require.Equal(t, 0, res.exitCode, res.output())

	content := readOutput(t, path)
	assert.True(t, strings.HasPrefix(content, "> GET "), content)
	assert.Contains(t, content, "101 Switching Protocols")
	assert.Contains(t, content, "<-\none\none\n\n")
	assert.NotContains(t, content, "\x00")
}

func TestOutputFile_SameAsStdoutHoldsEveryMessage(t *testing.T) {
	const count = 200

	msgs := make([]message, 0, count)

	var want strings.Builder

	for i := range count {
		data := fmt.Sprintf("message %d", i)
		msgs = append(msgs, text(data))
		want.WriteString("<-\n" + data + "\n" + data + "\n\n")
	}

	srv := startServer(t, push(msgs...))
	path := filepath.Join(t.TempDir(), "log")

	res := runRedirected(t, openStream(t, path, os.O_TRUNC), nil, srv.url, "-o", "/dev/stdout")

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, want.String(), readOutput(t, path))

	piped := runWsget(t, srv.url, "-o", "/dev/stdout")
	assert.Equal(t, want.String(), piped.stdout, "a file must hold the same as a pipe")
}

func TestOutputFile_SameAsStderr(t *testing.T) {
	tests := []struct {
		name     string
		ending   string
		code     websocket.StatusCode
		exitCode int
	}{
		{name: "notice", code: websocket.StatusNormalClosure, ending: closeNotice},
		{name: "error", code: websocket.StatusInternalError, ending: "Error: ", exitCode: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, func(ctx context.Context, s *server, c *websocket.Conn) {
				if err := c.Write(ctx, websocket.MessageText, []byte("one")); err != nil {
					return
				}

				closeWith(tt.code)(ctx, s, c)
			})
			log := writeOldOutput(t, "old log\n")

			res := runRedirected(t, nil, openStream(t, log, os.O_APPEND), srv.url, "-o", "/dev/stderr")

			require.Equal(t, tt.exitCode, res.exitCode, res.output())
			assert.Equal(t, "<-\none\n", res.stdout)

			content := readOutput(t, log)
			assert.True(t, strings.HasPrefix(content, "old log\none\n\n"+tt.ending), content)
		})
	}
}

func TestOutputFile_EmptiedWhenStdoutIsAnotherFile(t *testing.T) {
	srv := startServer(t, push(text("one")))
	log := writeOldOutput(t, "old log\n")
	path := writeOldOutput(t, strings.Repeat("old capture\n", 100))

	res := runRedirected(t, openStream(t, log, os.O_APPEND), nil, srv.url, "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, "old log\n<-\none\n", readOutput(t, log))
	assert.Equal(t, "one\n\n", readOutput(t, path))
}

// limitAccess changes the mode of an output file to one that refuses the user some access.
func limitAccess(t *testing.T, path string, mode os.FileMode) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root may read and write every file")
	}

	require.NoError(t, os.Chmod(path, mode))
}

// readLimited returns the content of an output file whose access was limited by limitAccess.
func readLimited(t *testing.T, path string) string {
	t.Helper()

	require.NoError(t, os.Chmod(path, 0o600))

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(content)
}

func TestOutputFile_WriteOnly(t *testing.T) {
	srv := startServer(t, echo)
	path := writeOldOutput(t, strings.Repeat("old capture\n", 100))
	limitAccess(t, path, 0o200)

	res := runWsget(t, srv.url, "-r", "hello", "-w", "5", "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, "hello\n\nhello\n\n", readLimited(t, path))
}

func TestOutputFile_WriteOnlyKeptWhenConnectionFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)

	path := writeOldOutput(t, "old capture\n")
	limitAccess(t, path, 0o200)

	res := runWsget(t, "ws"+strings.TrimPrefix(srv.URL, "http"), "-r", "hello", "-w", "5", "-o", path)

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stderr, "websocket connection failed")
	assert.Equal(t, "old capture\n", readLimited(t, path))
}

func TestOutputFile_NotWritable(t *testing.T) {
	var requests atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	path := writeOldOutput(t, "old capture\n")
	limitAccess(t, path, 0o400)

	res := runWsget(t, "ws"+strings.TrimPrefix(srv.URL, "http"), "-r", "hello", "-w", "5", "-o", path)

	assert.Equal(t, 1, res.exitCode)
	assert.Contains(t, res.stderr, "fail to open output file: open "+path+": permission denied")
	assert.Zero(t, requests.Load(), "wsget must fail before it connects")
	assert.Equal(t, "old capture\n", readLimited(t, path))
}

// Opening a named pipe for writing only waits for a reader, so wsget must not do that.
func TestOutputFile_NamedPipeWithoutReader(t *testing.T) {
	srv := startServer(t, echo)
	path := filepath.Join(t.TempDir(), "pipe")
	require.NoError(t, syscall.Mkfifo(path, 0o600))

	res := runWsget(t, srv.url, "-r", "hello", "-w", "5", "-o", path)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, []message{text("hello")}, srv.messages())
	assert.Equal(t, "->\nhello\n<-\nhello\n", res.stdout)
}

func TestStdout_HasNoColourCodes(t *testing.T) {
	srv := startServer(t, echo)

	script := writeScript(t,
		"send plain text",
		"wait 5",
		`send {"text":"a","number":1,"bool":true,"null":null}`,
		"wait 5",
		"sendbin AAEC/w==",
		"wait 5",
		"ping",
		"exit",
	)

	res := runWsget(t, srv.url, "-v", "-i", script)

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Contains(t, res.stdout, "<- pong")
	assert.NotContains(t, res.stdout, "\x1b")
}
