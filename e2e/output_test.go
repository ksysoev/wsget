//go:build e2e

package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
