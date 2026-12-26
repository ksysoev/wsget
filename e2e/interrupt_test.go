//go:build e2e

package e2e

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
)

// stuck is the behaviour of a server that reads one message and then nothing, so it never answers a ping.
var stuck = afterRequest(func(ctx context.Context, _ *server, _ *websocket.Conn) {
	<-ctx.Done()
})

// interrupt presses keys, which end with Ctrl+C, and checks that wsget exits as quit does, within a second.
// It returns everything the terminal received.
func (term *terminal) interrupt(t *testing.T, keys string) string {
	t.Helper()

	pressed := time.Now()
	output := term.quit(t, keys)

	assert.Less(t, time.Since(pressed), time.Second)
	term.assertUsable(t, output)

	return output
}

func TestCommand_CtrlCEndsSession(t *testing.T) {
	const pause = "pause"

	configDir := t.TempDir()
	writeMacro(t, configDir, "pause.yaml", macroFile(serverDomain, pause, "send hello", "sleep 60", "send after"))
	// A request of 16 MB blocks when nobody reads it. A script with that much text would take seconds to parse.
	writeMacro(t, configDir, "flood.yaml", macroFile(serverDomain, "flood",
		`'send {{$mb := printf "%01000000d" 0}}`+strings.Repeat("{{$mb}}", 16)+`'`))

	tests := []struct {
		serve   behaviour
		name    string
		keys    string
		running string
		args    []string
		script  []string
	}{
		{name: "request without a limit", args: []string{"-r", "hello", "-w", "0"}},
		{name: "request with a limit", args: []string{"-r", "hello", "-w", "60"}},
		{name: "wait", script: []string{"send hello", "wait 0", "send after"}},
		{name: "sleep", script: []string{"send hello", "sleep 60", "send after"}},
		{name: "send", script: []string{"send hello", "flood", "send after"}, serve: stuck},
		{name: "ping", script: []string{"send hello", "ping", "send after"}, serve: stuck, running: "-> ping"},
		{name: "repeat", script: []string{"send hello", "repeat 3 sleep 60", "send after"}},
		{name: "macro", script: []string{pause, "send after"}},
		{name: "repeated macro", script: []string{"repeat 3 " + pause, "send after"}},
		{
			name:   "after more keys than the keyboard buffers hold",
			script: []string{"send hello", "sleep 60", "send after"},
			keys:   keyCtrlD + strings.Repeat("hello"+keyEnter, 100),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serve := tt.serve
			if serve == nil {
				serve = silent
			}

			srv := startServer(t, serve)

			args := append([]string{srv.url}, tt.args...)
			if tt.script != nil {
				args = append(args, "-i", writeScript(t, tt.script...))
			}

			term := startTerminal(t, []string{"WSGET_CONFIG_DIR=" + configDir}, args...)
			term.waitFor(t, "hello")
			term.waitFor(t, tt.running)
			term.waitUntil(t, "the server got the request", func() bool { return len(srv.messages()) > 0 })

			output := term.interrupt(t, tt.keys+keyCtrlC)

			assert.NotContains(t, output, "after")
			assert.Equal(t, []message{text("hello")}, srv.messages())
		})
	}
}

func TestCommand_CtrlCEndsSessionFromCommandMode(t *testing.T) {
	configDir := t.TempDir()
	writeMacro(t, configDir, "pause.yaml", macroFile(serverDomain, "pause", "sleep 60", "send after"))

	for _, command := range []string{"wait 0", "sleep 60", "pause"} {
		t.Run(command, func(t *testing.T) {
			srv := startServer(t, silent)

			term := startEditorIn(t, configDir, srv.url)
			term.leaveEditor(t)

			term.open(t, keyColon, commandPrompt)
			term.submit(t, command)
			term.waitFor(t, hideCursor)

			term.interrupt(t, keyCtrlC)
			assert.Empty(t, srv.messages())
		})
	}
}

func TestCommand_OtherKeysDoNotInterrupt(t *testing.T) {
	tests := []struct {
		name string
		keys string
	}{
		{name: "letters", keys: "abc"},
		{name: "Enter", keys: keyEnter},
		{name: "Esc", keys: keyEsc},
		{name: "Ctrl+D", keys: keyCtrlD},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			// The sleep gives wsget the time to get the key while a command runs.
			script := writeScript(t, "send hello", "sleep 1", "wait 5", "send after", "wait 5", "exit")

			term := startTerminal(t, nil, srv.url, "-i", script)
			term.waitFor(t, "hello")
			term.press(t, tt.keys)

			assertSuccess(t, term.wait(t), "")
			assert.Equal(t, []message{text("hello"), text("after")}, srv.messages())
		})
	}
}

func TestFuzzySearch_CtrlCOnlyClosesSearch(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.press(t, keyCtrlR)
	term.waitFor(t, "fuzzy> ")
	term.press(t, keyCtrlC)
	term.submit(t, "still here")
	term.waitForReply(t, "still here")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("still here")}, srv.messages())
}

func TestFuzzySearch_EndOfSessionClearsMatches(t *testing.T) {
	const (
		// The codes that end the drawing of a list with one match: they move the cursor back to the query.
		drawn = "\x1b[1A\rfuzzy> "
		// The codes that clear the list and then the prompt of the editor above it.
		cleared = "\r\x1b[K\x1b[J" + "\x1b[1A\x1b[2K" + hideCursor
	)

	configDir := t.TempDir()
	saveRequests(t, configDir, "hi")

	tests := []struct {
		end  func(t *testing.T, term *terminal, closeConn func())
		name string
	}{
		{name: "SIGINT", end: func(t *testing.T, term *terminal, _ func()) { t.Helper(); term.signal(t, syscall.SIGINT) }},
		{name: "SIGTERM", end: func(t *testing.T, term *terminal, _ func()) { t.Helper(); term.signal(t, syscall.SIGTERM) }},
		{name: "server close", end: func(_ *testing.T, _ *terminal, closeConn func()) { closeConn() }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			closing, closeConn := context.WithCancel(context.Background())
			defer closeConn()

			srv := startServer(t, func(ctx context.Context, s *server, c *websocket.Conn) {
				<-closing.Done()
				closeWith(websocket.StatusNormalClosure)(ctx, s, c)
			})

			term := startEditorIn(t, configDir, srv.url)
			term.press(t, keyCtrlR)
			term.waitFor(t, "> hi")
			term.waitFor(t, drawn)
			tt.end(t, term, closeConn)

			res := term.wait(t)

			assertSuccess(t, res, "")
			term.assertUsable(t, res.stdout)

			_, after, _ := strings.Cut(res.stdout, drawn)
			assert.True(t, strings.HasPrefix(after, cleared), visible(after))
			assert.Empty(t, srv.messages())
		})
	}
}
