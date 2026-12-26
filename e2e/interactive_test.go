//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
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

// TestEditor_LineFeedAddsLineBreak writes bare line feeds, which "tmux paste-buffer -r" sends for line breaks.
func TestEditor_LineFeedAddsLineBreak(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.press(t, "a\nb\n\nc")
	term.waitFor(t, "a\r\nb\r\n\r\nc")

	// After a pause it is Ctrl+J typed by hand.
	time.Sleep(pasteGap)
	term.press(t, "\n")
	term.waitFor(t, "\r\n")
	term.typeText(t, "d")

	term.press(t, keyCtrlS)
	term.waitFor(t, "<-")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("a\nb\n\nc\nd")}, srv.messages())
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

// assertUsable checks that wsget left the terminal the way a shell expects it: what is typed is shown and
// handed over line by line, and the cursor is visible.
func (term *terminal) assertUsable(t *testing.T, output string) {
	t.Helper()

	settings, err := term.settings()
	if assert.NoError(t, err) {
		assert.NotZero(t, settings.Lflag&unix.ECHO, "typed text is not shown")
		assert.NotZero(t, settings.Lflag&unix.ICANON, "the terminal is still in raw mode")
	}

	assert.GreaterOrEqual(t, strings.LastIndex(output, showCursor), strings.LastIndex(output, hideCursor),
		"the cursor is not visible after the exit")
}

func TestConnecting_CtrlCEndsSession(t *testing.T) {
	tests := []struct {
		name   string
		before string
		key    string
		args   []string
	}{
		{name: "alone", key: keyCtrlC},
		{name: "in an extended form", key: keyKittyCtrlC},
		{name: "after other keys", before: "hello" + keyEnter + keyCtrlD, key: keyCtrlC},
		{name: "with a request", key: keyCtrlC, args: []string{"-r", "hello", "-w", "5"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startHangingServer(t)

			term := startTerminal(t, nil, append([]string{srv.url, "-t", "0"}, tt.args...)...)
			term.waitUntil(t, "it opened the keyboard", term.isRaw)
			term.waitUntil(t, "it sent the handshake", func() bool { return srv.headers() != nil })

			pressed := time.Now()

			term.press(t, tt.before+tt.key)
			res := term.wait(t)

			assert.Less(t, time.Since(pressed), time.Second)
			assertSuccess(t, res, "")
			assert.Empty(t, res.stdout)
			term.assertUsable(t, res.stdout)
		})
	}
}

func TestConnecting_OtherKeysDoNotStopFailure(t *testing.T) {
	tests := []struct {
		name string
		keys string
	}{
		{name: "one letter", keys: "a"},
		{name: "Enter", keys: keyEnter},
		{name: "Esc", keys: keyEsc},
		{name: "Ctrl+D", keys: keyCtrlD},
		{name: "more than the keyboard buffers hold", keys: strings.Repeat("hello", 100)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startHangingServer(t)

			term := startTerminal(t, nil, srv.url, "-t", "2")
			term.waitUntil(t, "it opened the keyboard", term.isRaw)
			term.press(t, tt.keys)

			res := term.wait(t)

			// In a terminal, stderr is part of stdout: the error must be all there is.
			assert.Equal(t, 1, res.exitCode, res.output())
			assert.Regexp(t, `^Error: [^\r\n]*context deadline exceeded[^\r\n]*\r\n$`, res.stdout)
			assert.Equal(t, 1, strings.Count(res.stdout, "context deadline exceeded"), res.output())
			term.assertUsable(t, res.stdout)
		})
	}
}

func TestConnecting_KeysAreKeptForEditor(t *testing.T) {
	release := make(chan struct{})

	srv := start(t, echo, func(h http.Handler) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
				h.ServeHTTP(w, r)
			case <-r.Context().Done():
			}
		}))
	})

	term := startTerminal(t, nil, srv.url)
	term.waitUntil(t, "it opened the keyboard", term.isRaw)
	term.press(t, "typed early")
	close(release)

	term.waitFor(t, showCursor)
	term.waitFor(t, "typed early")
	term.submit(t, " and late")
	term.waitForReply(t, "typed early and late")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("typed early and late")}, srv.messages())
}

func TestEditor_ClearsTextLongerThanTerminalRow(t *testing.T) {
	const (
		fullRow = "0123456789012345678901234567890123456789"
		rest    = "abcdefghij"
		// The codes that clear both rows of the text and leave the cursor at the beginning of the first one.
		cleared = "\x1b[2K\r\x1b[1A\x1b[2K\r"
		// The codes that clear the prompt above the text when the editor closes.
		closed = "\x1b[1A\x1b[2K" + hideCursor
	)

	// typeLong types a text of two rows. The cursor goes to the second row as soon as the first one is full.
	typeLong := func(t *testing.T, term *terminal) {
		t.Helper()
		term.press(t, fullRow+rest)
		term.waitFor(t, fullRow+" \r"+rest)
	}

	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "short")

	term := startEditorIn(t, configDir, srv.url)
	require.NoError(t, pty.Setsize(term.tty, &pty.Winsize{Rows: 24, Cols: 40}))

	typeLong(t, term)
	term.press(t, keyCtrlU)
	term.waitFor(t, cleared)

	typeLong(t, term)
	term.press(t, keyUp)
	term.waitFor(t, cleared+"short")
	term.press(t, keyCtrlU)
	term.waitFor(t, "\x1b[2K\r")

	typeLong(t, term)
	term.pressEnter(t)
	term.waitFor(t, cleared+closed)
	term.waitForReply(t, fullRow+rest)
	term.open(t, keyEnter, "->")

	typeLong(t, term)
	term.press(t, keyEsc)
	term.waitFor(t, cleared+closed)

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text(fullRow + rest)}, srv.messages())
}

func TestEditor_ShowsPartOfTextTallerThanTerminal(t *testing.T) {
	const (
		rowA = "aaaaaaaaaaaaaaaaaaaa"
		rowB = "bbbbbbbbbbbbbbbbbbbb"
		rowC = "cccccccccccccccccccc"
		rowD = "ddddd"
	)

	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	require.NoError(t, pty.Setsize(term.tty, &pty.Winsize{Rows: 4, Cols: 20}))

	// Three rows are left under the prompt, so the fourth one replaces the first.
	term.press(t, rowA+rowB+rowC+rowD)
	term.waitFor(t, rowA+" \r"+rowB+" \r")
	term.waitFor(t, "\x1b[2A\r\x1b[1M")
	term.waitFor(t, "c \r"+rowD)

	// At the beginning of the text, the first three rows are shown again, and typing changes them.
	term.press(t, "\x1b[H")
	term.waitFor(t, "\x1b[2A\r\x1b[J"+rowA+rowB+rowC+"\x1b[2A\r")
	term.press(t, "X")
	term.waitFor(t, "\r\x1b[JX"+rowA+rowB+rowC[1:]+"\x1b[2A\r\x1b[1C")

	// Closing the editor clears the three rows and the prompt.
	term.pressEnter(t)
	term.waitFor(t, "\r\x1b[J\x1b[1A\x1b[2K"+hideCursor)
	term.waitForReply(t, "X"+rowA+rowB+rowC+rowD)

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("X" + rowA + rowB + rowC + rowD)}, srv.messages())
}
