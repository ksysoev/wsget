//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file hold wsget to the "Exit codes" table in the README.
// If one of them fails, the table is right and wsget is wrong.

const (
	// errorPrefix starts the line that reports an error.
	errorPrefix = "Error: "
	// usageHeader starts the usage text.
	usageHeader = "Usage:"
	// sentHello is what wsget prints after it sent the request "hello".
	sentHello = "->\nhello\n"
)

// assertSuccess checks that wsget exited with code 0 and wrote exactly stderr to stderr.
// Neither stream may hold an error or the usage text.
func assertSuccess(t *testing.T, res result, stderr string) {
	t.Helper()

	assert.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, stderr, res.stderr)
	assert.NotContains(t, res.stdout, errorPrefix)
	assert.NotContains(t, res.stdout, usageHeader)
}

// assertFailure checks that wsget exited with code 1 and reported one error, with reason in it, on stderr only.
// It does not check for the usage text.
func assertFailure(t *testing.T, res result, reason string) {
	t.Helper()

	assert.Equal(t, 1, res.exitCode, res.output())
	assert.True(t, strings.HasPrefix(res.stderr, errorPrefix), res.output())
	assert.Equal(t, 1, strings.Count(res.stderr, errorPrefix), "times the error is printed\n%s", res.output())
	assert.NotContains(t, res.stdout, errorPrefix)

	if reason != "" {
		assert.Equal(t, 1, strings.Count(res.stderr, reason), "times %q is printed\n%s", reason, res.output())
	}
}

// assertSessionFailure is assertFailure for a session that was set up: it must not print the usage text.
func assertSessionFailure(t *testing.T, res result, reason string) {
	t.Helper()

	assertFailure(t, res, reason)
	assert.NotContains(t, res.output(), usageHeader)
}

func TestExitCode_ScriptEndsWithExit(t *testing.T) {
	srv := startServer(t, echo)

	res := runWsget(t, srv.url, "-i", writeScript(t, "send hello", "wait 5", "exit"))

	assertSuccess(t, res, "")
	assert.Equal(t, sentHello+"<-\nhello\n", res.stdout)
}

func TestExitCode_ServerClosesNormally(t *testing.T) {
	statuses := []struct {
		name string
		code websocket.StatusCode
	}{
		{name: "status 1000", code: websocket.StatusNormalClosure},
		{name: "no status", code: websocket.StatusNoStatusRcvd},
	}

	for _, status := range statuses {
		t.Run(status.name, func(t *testing.T) {
			t.Run("while listening", func(t *testing.T) {
				srv := startServer(t, closeWith(status.code))

				res := runWsget(t, srv.url)

				assertSuccess(t, res, closeNotice)
				assert.Empty(t, res.stdout)
			})

			t.Run("after the request is sent", func(t *testing.T) {
				srv := startServer(t, afterRequest(closeWith(status.code)))

				res := runWsget(t, srv.url, "-r", "hello")

				assertSuccess(t, res, closeNotice)
				assert.Equal(t, sentHello, res.stdout)
			})

			t.Run("after the script is finished", func(t *testing.T) {
				srv := startServer(t, afterRequest(closeWith(status.code)))

				res := runWsget(t, srv.url, "-i", writeScript(t, "send hello"))

				assertSuccess(t, res, closeNotice)
				assert.Equal(t, sentHello, res.stdout)
			})
		})
	}
}

func TestExitCode_Signals(t *testing.T) {
	signals := []struct {
		signal os.Signal
		name   string
	}{
		{name: "SIGINT", signal: syscall.SIGINT},
		{name: "SIGTERM", signal: syscall.SIGTERM},
	}

	// The commands take longer than a process may run, so wsget cannot exit in time without the signal.
	tests := []struct {
		name   string
		stdout string
		script []string
	}{
		{name: "while listening", stdout: "<-\nwelcome\n"},
		{name: "during a wait", script: []string{"wait 5", "send hello", "wait 60"}, stdout: "<-\nwelcome\n" + sentHello},
		{name: "during a sleep", script: []string{"wait 5", "send hello", "sleep 60"}, stdout: "<-\nwelcome\n" + sentHello},
	}

	for _, sig := range signals {
		t.Run(sig.name, func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					srv := startServer(t, func(ctx context.Context, s *server, c *websocket.Conn) {
						if err := c.Write(ctx, websocket.MessageText, []byte("welcome")); err != nil {
							return
						}

						silent(ctx, s, c)
					})

					args := []string{srv.url}
					if tt.script != nil {
						args = append(args, "-i", writeScript(t, tt.script...))
					}

					p := startWsget(t, args...)
					p.waitUntil(t, "it printed the messages", func() bool { return p.stdout.String() == tt.stdout })
					p.signal(t, sig.signal)

					res := p.wait(t)

					assertSuccess(t, res, "")
					assert.Equal(t, tt.stdout, res.stdout)
				})
			}

			t.Run("while connecting", func(t *testing.T) {
				srv := startHangingServer(t)

				p := startWsget(t, srv.url, "-t", "0")
				p.waitUntil(t, "it sent the handshake", func() bool { return srv.headers() != nil })
				p.signal(t, sig.signal)

				res := p.wait(t)

				assertSuccess(t, res, "")
				assert.Empty(t, res.stdout)
			})
		})
	}
}

func TestExitCode_ConnectFails(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		// Nothing listens on the port of a server that was closed.
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()

		res := runWsget(t, webSocketURL(srv))

		assertSessionFailure(t, res, "connection refused")
		assert.Empty(t, res.stdout)
	})

	t.Run("no WebSocket upgrade", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(srv.Close)

		res := runWsget(t, webSocketURL(srv))

		assertSessionFailure(t, res, "404")
		assert.Empty(t, res.stdout)
	})

	t.Run("handshake timeout", func(t *testing.T) {
		srv := startHangingServer(t)

		res := runWsget(t, srv.url, "-t", "1")

		assertSessionFailure(t, res, "context deadline exceeded")
		assert.Empty(t, res.stdout)
		assert.NotNil(t, srv.headers(), "the server got no handshake")
	})
}

func TestExitCode_ConnectionEndsWithError(t *testing.T) {
	tests := []struct {
		end  behaviour
		name string
		// reason is empty for a dropped connection: its wording depends on the system and on timing.
		reason string
	}{
		{name: "status 1001", end: closeWith(websocket.StatusGoingAway), reason: "StatusGoingAway"},
		{name: "status 1011", end: closeWith(websocket.StatusInternalError), reason: "StatusInternalError"},
		{name: "dropped", end: drop},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("while listening", func(t *testing.T) {
				srv := startServer(t, tt.end)

				res := runWsget(t, srv.url)

				assertSessionFailure(t, res, tt.reason)
				assert.Empty(t, res.stdout)
			})

			t.Run("while waiting for a reply", func(t *testing.T) {
				srv := startServer(t, afterRequest(tt.end))

				res := runWsget(t, srv.url, "-r", "hello", "-w", "5")

				assertSessionFailure(t, res, tt.reason)
				assert.Equal(t, sentHello, res.stdout)
			})
		})
	}
}

func TestExitCode_NoReplyInTime(t *testing.T) {
	srv := startServer(t, silent)

	res := runWsget(t, srv.url, "-r", "hello", "-w", "1")

	assertSessionFailure(t, res, "timeout: 1s")
	assert.Equal(t, sentHello, res.stdout)
	assert.Equal(t, []message{text("hello")}, srv.messages())
}

func TestExitCode_ServerClosesBeforeCommandsFinish(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "request with a wait", args: []string{"-r", "hello", "-w", "5"}},
		{name: "script in a wait", args: []string{"-i", writeScript(t, "send hello", "wait 5", "exit")}},
		{name: "script in a sleep", args: []string{"-i", writeScript(t, "send hello", "sleep 60", "exit")}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, afterRequest(push()))

			res := runWsget(t, append([]string{srv.url}, tt.args...)...)

			assertSessionFailure(t, res, "connection closed by the server before the commands finished")
			assert.NotContains(t, res.stderr, closeNotice)
			assert.Equal(t, sentHello, res.stdout)
		})
	}
}

func TestExitCode_InvalidScript(t *testing.T) {
	invalidYAML := filepath.Join(t.TempDir(), "script.yaml")
	require.NoError(t, os.WriteFile(invalidYAML, []byte("- send \"hello\n- [exit\n"), 0o600))

	tests := []struct {
		name   string
		path   string
		reason string
	}{
		{name: "missing file", path: filepath.Join(t.TempDir(), "missing.yaml"), reason: "failed to read input file"},
		{name: "invalid YAML", path: invalidYAML, reason: "failed to parse YAML"},
		{name: "unknown command", path: writeScript(t, "send hello", "bogus"), reason: "unknown command: bogus"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, silent)

			res := runWsget(t, srv.url, "-i", tt.path)

			assertSessionFailure(t, res, tt.reason)
			assert.Empty(t, res.stdout)
		})
	}
}

func TestExitCode_InvalidArguments(t *testing.T) {
	tests := []struct {
		name   string
		reason string
		args   []string
	}{
		{name: "no URL", reason: "accepts 1 arg(s), received 0"},
		{name: "unknown flag", args: []string{"--bogus"}, reason: "unknown flag: --bogus"},
		{name: "wait without a request", args: []string{"-w", "5"}, reason: "could be used only with request"},
		{name: "invalid header", args: []string{"-H", "no colon"}, reason: "invalid header: it must look like"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, silent)

			args := tt.args
			if args != nil {
				args = append([]string{srv.url}, args...)
			}

			res := runWsget(t, args...)

			assertFailure(t, res, tt.reason)
			assert.Equal(t, 1, strings.Count(res.stderr, usageHeader), res.output())
			assert.Empty(t, res.stdout)
			assert.Nil(t, srv.headers(), "wsget connected to the server")
		})
	}
}
