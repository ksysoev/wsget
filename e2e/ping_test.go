//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file check that the messages wsget receives while a ping waits for its pong are always
// printed and written to the output file, however the session ends.

const (
	// heldOutput is what wsget prints for the messages of heldMessages.
	heldOutput = "<-\none\n0101 <-\nAAEC\n<-\nthree\n"
	// heldCapture is what the output file holds after the request "hello" and the messages of heldMessages.
	heldCapture = "hello\n\none\n\nAAEC\n\nthree\n\n"
)

// heldMessages returns the messages a server sends while wsget waits for a pong.
func heldMessages() []message {
	return []message{text("one"), binary("\x00\x01\x02"), text("three")}
}

// pushAndAnswer returns the behaviour of a server that sends heldMessages after a request, before it answers a ping.
func pushAndAnswer() behaviour {
	return afterRequest(func(ctx context.Context, s *server, c *websocket.Conn) {
		for _, msg := range heldMessages() {
			if err := c.Write(ctx, msg.kind, []byte(msg.data)); err != nil {
				return
			}
		}

		// Reading is what answers the ping.
		silent(ctx, s, c)
	})
}

// assertCapture checks that the output file at path holds heldCapture.
func assertCapture(t *testing.T, path string) {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, heldCapture, string(content))
}

func TestPing_InterruptPrintsHeldMessages(t *testing.T) {
	tests := []struct {
		serve behaviour
		// holding tells that wsget has received all of heldMessages.
		holding func(p *process, srv *server) bool
		name    string
		stdout  string
		script  []string
	}{
		{
			name:    "during the ping",
			serve:   pushDuringPing(heldMessages()...),
			holding: func(_ *process, srv *server) bool { return srv.ponged.Load() },
			script:  []string{"send hello", "ping", "send after"},
			stdout:  `^->\nhello\n-> ping\n` + heldOutput + `$`,
		},
		{
			name:    "during a sleep after the ping",
			serve:   pushAndAnswer(),
			holding: func(p *process, _ *server) bool { return strings.Contains(p.stdout.String(), "<- pong") },
			script:  []string{"send hello", "ping", "sleep 60", "send after"},
			stdout:  `^->\nhello\n-> ping\n<- pong, [^\n]+\n` + heldOutput + `$`,
		},
	}

	signals := []struct {
		signal os.Signal
		name   string
	}{
		{name: "SIGINT", signal: syscall.SIGINT},
		{name: "SIGTERM", signal: syscall.SIGTERM},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, sig := range signals {
				t.Run(sig.name, func(t *testing.T) {
					srv := startServer(t, tt.serve)
					path := filepath.Join(t.TempDir(), "output.txt")

					p := startWsget(t, srv.url, "-i", writeScript(t, tt.script...), "-o", path)
					p.waitUntil(t, "it received the messages", func() bool { return tt.holding(p, srv) })
					p.signal(t, sig.signal)

					res := p.wait(t)

					assertSuccess(t, res, "")
					assert.Regexp(t, tt.stdout, res.stdout)
					assertCapture(t, path)
					assert.Equal(t, []message{text("hello")}, srv.messages())
				})
			}

			t.Run("Ctrl+C", func(t *testing.T) {
				srv := startServer(t, tt.serve)
				path := filepath.Join(t.TempDir(), "output.txt")

				term := startTerminal(t, nil, srv.url, "-i", writeScript(t, tt.script...), "-o", path)
				term.waitUntil(t, "it received the messages", func() bool { return tt.holding(term.process, srv) })

				output := term.interrupt(t, keyCtrlC)

				// The terminal output has colours, so only the file is compared as a whole.
				for _, msg := range []string{"one", "AAEC", "three"} {
					assert.Equal(t, 1, strings.Count(output, msg), "times %q is printed", msg)
				}

				assertCapture(t, path)
				assert.Equal(t, []message{text("hello")}, srv.messages())
			})
		})
	}
}

func TestPing_InterruptedEditorClearsTextBeforeHeldMessages(t *testing.T) {
	// The codes that clear the text and then the prompt above it.
	const cleared = "\x1b[2K\r" + "\x1b[1A\x1b[2K" + hideCursor

	tests := []struct {
		interrupt func(t *testing.T, term *terminal)
		name      string
	}{
		{name: "Ctrl+C", interrupt: func(t *testing.T, term *terminal) { t.Helper(); term.press(t, keyCtrlC) }},
		{name: "Ctrl+D", interrupt: func(t *testing.T, term *terminal) { t.Helper(); term.press(t, keyCtrlD) }},
		{name: "SIGINT", interrupt: func(t *testing.T, term *terminal) { t.Helper(); term.signal(t, syscall.SIGINT) }},
		{name: "SIGTERM", interrupt: func(t *testing.T, term *terminal) { t.Helper(); term.signal(t, syscall.SIGTERM) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, pushAndAnswer())

			term := startTerminal(t, nil, srv.url, "-i", writeScript(t, "send hello", "ping", "edit draft"))
			term.waitFor(t, "<- pong")
			term.waitFor(t, showCursor+"draft")
			tt.interrupt(t, term)

			res := term.wait(t)

			assertSuccess(t, res, "")

			_, after, _ := strings.Cut(res.stdout, showCursor+"draft")
			assert.Regexp(t, "^"+regexp.QuoteMeta(cleared)+`<-\r\none\r\n`, colourCode.ReplaceAllString(after, ""))
			assert.Equal(t, []message{text("hello")}, srv.messages())
		})
	}
}

func TestPing_ExitPrintsHeldMessages(t *testing.T) {
	tests := []struct {
		name   string
		script []string
	}{
		{name: "right after the ping", script: []string{"send hello", "ping", "exit"}},
		{name: "after a wait took one of them", script: []string{"send hello", "ping", "wait 5", "exit"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, pushAndAnswer())
			path := filepath.Join(t.TempDir(), "output.txt")

			res := runWsget(t, srv.url, "-i", writeScript(t, tt.script...), "-o", path)

			assertSuccess(t, res, "")
			assert.Regexp(t, `^->\nhello\n-> ping\n<- pong, [^\n]+\n`+heldOutput+`$`, res.stdout)
			assertCapture(t, path)
		})
	}
}

func TestPing_ServerClosePrintsHeldMessages(t *testing.T) {
	srv := startServer(t, afterRequest(func(ctx context.Context, s *server, c *websocket.Conn) {
		s.ignorePings.Store(true)
		push(heldMessages()...)(ctx, s, c)
	}))
	path := filepath.Join(t.TempDir(), "output.txt")

	res := runWsget(t, srv.url, "-i", writeScript(t, "send hello", "ping", "exit"), "-o", path)

	assertSessionFailure(t, res, "connection closed by the server before the commands finished")
	assert.Equal(t, sentHello+"-> ping\n"+heldOutput, res.stdout)
	assertCapture(t, path)
}
