//go:build e2e

package e2e

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file check that a signal or Ctrl+C ends a session whose output is blocked, because nobody reads
// the pipe it goes to.

const (
	// blockedExitTime is how long wsget may take to exit after an interruption.
	blockedExitTime = 3 * time.Second
	// dropWarning is what wsget writes to stderr when it drops output.
	dropWarning = "Warning: not all output was written, because its reader did not take it in time\n"
	// stallTime is how long a slow reader takes nothing. It is longer than the time wsget gives it after an interruption.
	stallTime = 1500 * time.Millisecond
)

// flood is a message that no pipe can hold.
var flood = strings.Repeat("0123456789abcdef", 1<<16)

// sendFlood is the behaviour of a server that sends flood and keeps the connection open.
func sendFlood(ctx context.Context, s *server, c *websocket.Conn) {
	if err := c.Write(ctx, websocket.MessageText, []byte(flood)); err != nil {
		return
	}

	silent(ctx, s, c)
}

// replyFlood is sendFlood for a server that first waits for a request.
var replyFlood = afterRequest(sendFlood)

// newNamedPipe creates a named pipe and returns its path.
func newNamedPipe(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "pipe")
	require.NoError(t, syscall.Mkfifo(path, 0o600))

	return path
}

// startPiped starts wsget with a pipe as stdout and returns the end of the pipe to read from.
// If inTerminal is set, wsget has a terminal for its keyboard and stderr, which is the second result.
func startPiped(t *testing.T, configDir string, inTerminal bool, args ...string) (*process, *terminal, *os.File) {
	t.Helper()

	r, w, err := os.Pipe()
	require.NoError(t, err)

	t.Cleanup(func() { _ = r.Close() })

	p := newProcess(t, configDir, args...)
	p.cmd.Stdout = w

	if !inTerminal {
		p.cmd.Stderr = &p.stderr
		require.NoError(t, p.cmd.Start())
		require.NoError(t, w.Close())
		p.watch(t, p.cmd.Wait)

		return p, nil, r
	}

	tty, err := pty.Start(p.cmd)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	t.Cleanup(func() { _ = tty.Close() })

	p.watch(t, func() error {
		_, _ = io.Copy(&p.stdout, tty)

		return p.cmd.Wait()
	})

	return p, &terminal{process: p, tty: tty}, r
}

// waitForStart waits until the pipe r holds the start of what wsget prints, which must be want.
func waitForStart(t *testing.T, r io.Reader, want string) {
	t.Helper()

	start := make([]byte, len(want))
	_, err := io.ReadFull(r, start)
	require.NoError(t, err)
	require.Equal(t, want, string(start))
}

// assertDropped waits for the process to exit and checks that it did so in time, with code 0 and one warning.
func assertDropped(t *testing.T, p *process, interrupted time.Time) {
	t.Helper()

	res := p.wait(t)

	assert.Less(t, time.Since(interrupted), blockedExitTime)
	assertSuccess(t, res, dropWarning)
}

func TestBlockedOutput_SignalEndsSession(t *testing.T) {
	t.Parallel()

	sources := []struct {
		serve  behaviour
		name   string
		before string
		args   []string
		script []string
	}{
		{name: "message", serve: sendFlood, before: "<-\n"},
		{name: "reply to a request", serve: replyFlood, args: []string{"-r", "hi", "-w", "0"}, before: "->\nhi\n<-\n"},
		{name: "reply in a script", serve: replyFlood, script: []string{"send hi", "wait 0", "sleep 60"}, before: "->\nhi\n<-\n"},
		{name: "held message", serve: afterRequest(func(ctx context.Context, s *server, c *websocket.Conn) {
			sendFlood(ctx, s, c)
		}), script: []string{"send hi", "ping", "exit"}, before: "->\nhi\n-> ping\n"},
	}

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		for _, source := range sources {
			t.Run(sig.String()+"/"+source.name, func(t *testing.T) {
				t.Parallel()

				args := append([]string{"--no-input"}, source.args...)
				if source.script != nil {
					args = append(args, "-i", writeScript(t, source.script...))
				}

				t.Run("output file", func(t *testing.T) {
					t.Parallel()

					srv := startServer(t, source.serve)
					p := startWsget(t, append([]string{srv.url, "-o", newNamedPipe(t)}, args...)...)

					// The message goes to stdout first, and to the output file right after that.
					p.waitUntil(t, "it printed the message", func() bool { return strings.HasSuffix(p.stdout.String(), flood+"\n") })

					interrupted := time.Now()

					p.signal(t, sig)
					assertDropped(t, p, interrupted)
				})

				t.Run("stdout", func(t *testing.T) {
					t.Parallel()

					srv := startServer(t, source.serve)
					p, _, r := startPiped(t, t.TempDir(), false, append([]string{srv.url}, args...)...)
					waitForStart(t, r, source.before)

					if source.name == "held message" {
						waitForStart(t, r, "<- pong")
					}

					interrupted := time.Now()

					p.signal(t, sig)
					assertDropped(t, p, interrupted)
				})
			})
		}
	}
}

func TestBlockedOutput_CtrlCEndsSession(t *testing.T) {
	t.Run("output file", func(t *testing.T) {
		configDir := t.TempDir()
		srv := startServer(t, replyFlood)

		term := startTerminal(t, []string{"WSGET_CONFIG_DIR=" + configDir}, srv.url, "-o", newNamedPipe(t))
		term.waitUntil(t, "it opened the keyboard", term.isRaw)
		term.waitFor(t, showCursor)
		term.submit(t, "remember me")
		term.waitFor(t, flood)

		interrupted := time.Now()

		term.press(t, keyCtrlC)

		res := term.wait(t)

		assert.Less(t, time.Since(interrupted), blockedExitTime)
		assert.Equal(t, 0, res.exitCode)
		assert.Equal(t, 1, strings.Count(res.stdout, "Warning: "))
		assert.NotContains(t, res.stdout, errorPrefix)
		term.assertUsable(t, res.stdout)
		assert.Contains(t, readHistory(t, configDir, "history"), "remember me")
	})

	for _, closes := range []bool{false, true} {
		name := "stdout"
		serve := replyFlood

		if closes {
			name = "stdout after the server closed"
			serve = afterRequest(push(text(flood)))
		}

		t.Run(name, func(t *testing.T) {
			srv := startServer(t, serve)
			p, term, r := startPiped(t, t.TempDir(), true, srv.url, "-r", "hi")
			waitForStart(t, r, "->\nhi\n<-\n")

			if closes {
				// Nothing shows that wsget has noticed the end of the connection.
				time.Sleep(stallTime)
			}

			interrupted := time.Now()

			term.press(t, keyCtrlC)

			res := p.wait(t)

			assert.Less(t, time.Since(interrupted), blockedExitTime)
			assert.Equal(t, 0, res.exitCode, res.output())
			assert.Equal(t, 1, strings.Count(res.stdout, "Warning: "), res.output())
			term.assertUsable(t, res.stdout)
		})
	}

	t.Run("editor", func(t *testing.T) {
		srv := startServer(t, silent)
		p, term, _ := startPiped(t, t.TempDir(), true, srv.url)
		term.waitUntil(t, "it opened the keyboard", term.isRaw)

		// The editor shows the text, so a long one fills the pipe.
		for range 100 {
			term.press(t, strings.Repeat("x", 1000))
		}

		interrupted := time.Now()

		term.press(t, keyCtrlC)

		res := p.wait(t)

		assert.Less(t, time.Since(interrupted), blockedExitTime)
		assert.Equal(t, 0, res.exitCode, res.output())
		term.assertUsable(t, res.stdout)
	})
}

func TestBlockedOutput_SignalAfterServerClosed(t *testing.T) {
	srv := startServer(t, push(text(flood)))
	p, _, r := startPiped(t, t.TempDir(), false, srv.url, "--no-input")
	waitForStart(t, r, "<-\n")

	// The end of the connection alone starts no time limit.
	time.Sleep(stallTime)

	interrupted := time.Now()

	p.signal(t, syscall.SIGTERM)
	assertDropped(t, p, interrupted)
}

func TestBlockedOutput_SignalEndsSessionOfServerThatOnlySends(t *testing.T) {
	// It never reads, so it does not answer when wsget closes the connection.
	srv := startServer(t, func(ctx context.Context, _ *server, c *websocket.Conn) {
		var writeErr error
		for writeErr == nil {
			writeErr = c.Write(ctx, websocket.MessageText, []byte(flood))
		}
	})

	p, _, r := startPiped(t, t.TempDir(), false, srv.url, "--no-input")
	waitForStart(t, r, "<-\n")

	interrupted := time.Now()

	p.signal(t, syscall.SIGTERM)
	assertDropped(t, p, interrupted)
}

func TestBlockedOutput_SignalEndsSessionWithStderrInSamePipe(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)

	defer func() { _ = r.Close() }()

	srv := startServer(t, sendFlood)
	p := newProcess(t, t.TempDir(), srv.url, "--no-input")
	p.cmd.Stdout = w
	p.cmd.Stderr = w

	require.NoError(t, p.cmd.Start())
	require.NoError(t, w.Close())
	p.watch(t, p.cmd.Wait)
	waitForStart(t, r, "<-\n")

	interrupted := time.Now()

	p.signal(t, syscall.SIGTERM)

	assert.Equal(t, 0, p.wait(t).exitCode)
	assert.Less(t, time.Since(interrupted), blockedExitTime)
}

func TestBlockedOutput_ReaderTakesRestInTime(t *testing.T) {
	t.Run("stdout", func(t *testing.T) {
		srv := startServer(t, sendFlood)
		p, _, r := startPiped(t, t.TempDir(), false, srv.url, "--no-input")
		waitForStart(t, r, "<-\n")
		p.signal(t, syscall.SIGTERM)
		time.Sleep(200 * time.Millisecond)

		rest, err := io.ReadAll(r)

		require.NoError(t, err)
		assertSuccess(t, p.wait(t), "")
		assert.True(t, flood+"\n" == string(rest), "got %d bytes", len(rest))
	})

	t.Run("output file", func(t *testing.T) {
		srv := startServer(t, sendFlood)
		path := newNamedPipe(t)
		p := startWsget(t, srv.url, "--no-input", "-o", path)
		p.waitUntil(t, "it printed the message", func() bool { return strings.HasSuffix(p.stdout.String(), flood+"\n") })

		r, err := os.Open(path)
		require.NoError(t, err)

		defer func() { _ = r.Close() }()

		p.signal(t, syscall.SIGTERM)
		time.Sleep(200 * time.Millisecond)

		rest, err := io.ReadAll(r)

		require.NoError(t, err)
		assertSuccess(t, p.wait(t), "")
		assert.True(t, flood+"\n\n" == string(rest), "got %d bytes", len(rest))
	})
}

func TestBlockedOutput_SlowReaderGetsEverythingWithoutInterruption(t *testing.T) {
	srv := startServer(t, push(text(flood), text("last")))
	p, _, r := startPiped(t, t.TempDir(), false, srv.url, "--no-input")
	waitForStart(t, r, "<-\n")
	time.Sleep(stallTime)

	rest, err := io.ReadAll(r)

	require.NoError(t, err)
	assertSuccess(t, p.wait(t), closeNotice)
	assert.True(t, flood+"\n<-\nlast\n" == string(rest), "got %d bytes", len(rest))
}
