//go:build e2e

package e2e

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
)

// The colours of wsget's output in a terminal.
const (
	green   = "\x1b[32m"
	red     = "\x1b[31m"
	magenta = "\x1b[35m"
	cyan    = "\x1b[36m"
	reset   = "\x1b[0m"
)

// colourCode matches a code that sets or resets a colour.
var colourCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// welcomeLine is what wsget prints first in a terminal.
const welcomeLine = "Use Enter to input request and send it, Ctrl+C to exit\r\n"

// quit presses key and checks that wsget exits with code 0, without an error, and leaves the cursor visible.
// It returns everything the terminal received.
func (term *terminal) quit(t *testing.T, key string) string {
	t.Helper()

	term.press(t, key)

	res := term.wait(t)

	assertSuccess(t, res, "")
	assert.Greater(t, strings.LastIndex(res.stdout, showCursor), strings.LastIndex(res.stdout, hideCursor),
		"the cursor is not visible after the exit")

	return res.stdout
}

// leaveEditor presses Esc in the request editor and waits for connection mode.
func (term *terminal) leaveEditor(t *testing.T) {
	t.Helper()

	term.press(t, keyEsc)
	term.waitFor(t, hideCursor)
}

func TestEditor_SendsRequestsAndShowsReplies(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	assert.Equal(t, hideCursor+welcomeLine+green+"->"+reset+"\r\n"+showCursor, term.stdout.String())

	term.submit(t, "first request")
	term.waitFor(t, "<-")
	term.waitFor(t, "first request")

	term.press(t, keyEnter)
	term.waitFor(t, showCursor)
	term.submit(t, "second request")
	term.waitFor(t, "<-")
	term.waitFor(t, "second request")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("first request"), text("second request")}, srv.messages())
}

func TestEditor_BackslashContinuesOnNextLine(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.submit(t, `first line\`)
	term.submit(t, "second line")
	term.waitFor(t, "<-")
	term.waitFor(t, "first line\r\nsecond line")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("first line\nsecond line")}, srv.messages())
}

func TestEditor_EscReturnsWithoutSending(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.typeText(t, "draft")
	term.leaveEditor(t)

	// In connection mode Enter opens an empty editor. The server gets messages in order, so the reply to
	// the next request shows that the draft was not sent.
	term.press(t, keyEnter)
	term.waitFor(t, showCursor)
	term.submit(t, "hello")
	term.waitFor(t, "<-")
	term.waitFor(t, "hello")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("hello")}, srv.messages())
}

func TestInteractive_KeysEndSession(t *testing.T) {
	tests := []struct {
		name   string
		key    string
		editor bool
	}{
		{name: "Esc in connection mode", key: keyEsc},
		{name: "Ctrl+C in connection mode", key: keyCtrlC},
		{name: "Ctrl+D in connection mode", key: keyCtrlD},
		{name: "Ctrl+C in the editor", key: keyCtrlC, editor: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, silent)

			term := startEditor(t, srv.url)
			if !tt.editor {
				term.leaveEditor(t)
			}

			term.quit(t, tt.key)
			assert.Empty(t, srv.messages())
		})
	}
}

func TestInteractive_Colours(t *testing.T) {
	tests := []struct {
		name     string
		env      []string
		messages []string
		coloured bool
	}{
		{
			name:     "by default",
			messages: []string{green + "->\r\n", magenta + "hello" + reset, red + "<-\r\n", cyan + "hello" + reset},
			coloured: true,
		},
		{
			name:     "with NO_COLOR",
			env:      []string{"NO_COLOR=1"},
			messages: []string{"->\r\nhello\r\n<-\r\nhello\r\n"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			term := startEditor(t, srv.url, tt.env...)
			term.submit(t, "hello")

			for _, want := range tt.messages {
				term.waitFor(t, want)
			}

			output := term.quit(t, keyEsc)
			assert.Equal(t, tt.coloured, colourCode.MatchString(output), visible(output))
		})
	}
}

func TestNoInput_InTerminalOnlyPrintsMessages(t *testing.T) {
	typed := make(chan struct{})

	srv := startServer(t, func(ctx context.Context, s *server, c *websocket.Conn) {
		if err := c.Write(ctx, websocket.MessageText, []byte("first")); err != nil {
			return
		}

		select {
		case <-typed:
			push(text("last"))(ctx, s, c)
		case <-ctx.Done():
		}
	})

	term := startTerminal(t, nil, srv.url, "--no-input")
	term.waitFor(t, "first"+reset+"\r\n")

	// The system echoes what is typed, as wsget does not read the keyboard.
	term.press(t, "ignored"+keyEnter)
	term.waitFor(t, "ignored\r\n")
	close(typed)

	res := term.wait(t)

	assert.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, "<-\r\nfirst\r\nignored\r\n<-\r\nlast\r\n"+strings.ReplaceAll(closeNotice, "\n", "\r\n"),
		colourCode.ReplaceAllString(res.stdout, ""))
	assert.Empty(t, srv.messages())
}
