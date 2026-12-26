//go:build e2e

package e2e

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// The bytes a terminal sends for the special keys.
const (
	keyEnter = "\r"
	keyEsc   = "\x1b"
	keyTab   = "\t"
	keyUp    = "\x1b[A"
	keyCtrlB = "\x02"
	keyCtrlC = "\x03"
	keyCtrlD = "\x04"
	keyCtrlR = "\x12"
	keyCtrlS = "\x13"
	keyCtrlU = "\x15"
)

// The codes wsget sends to hide and show the cursor. The cursor is shown only in an editor and after the session.
const (
	hideCursor = "\x1b[?25l"
	showCursor = "\x1b[?25h"
)

// pasteGap is longer than the 250 microseconds within which wsget takes Enter for a part of pasted text.
const pasteGap = 2 * time.Millisecond

// terminal is a wsget process in a pseudo-terminal, with the test as its user.
// All the process writes, to stdout and to stderr, is in stdout, with "\r\n" at the end of a line.
type terminal struct {
	*process
	// tty is the user's side of the terminal: writing to it is typing.
	tty *os.File
	// seen is the length of the output that waitFor has already matched.
	seen int
}

// startTerminal starts the wsget binary with args in a pseudo-terminal, which is its controlling terminal.
// The variables in env, as "NAME=value", are added to the environment that startWsget describes.
// If the test fails, everything the terminal received is logged.
func startTerminal(t *testing.T, env []string, args ...string) *terminal {
	t.Helper()

	p := newProcess(t, t.TempDir(), args...)
	p.cmd.Env = append(p.cmd.Env, env...)

	tty, err := pty.Start(p.cmd)
	if err != nil {
		t.Fatalf("failed to start wsget %q in a terminal: %v", args, err)
	}

	// Cleanups run in reverse order, so the process has ended when this one runs.
	t.Cleanup(func() {
		_ = tty.Close()

		if t.Failed() {
			t.Logf("the terminal of wsget %q received:\n%s", args, result{stdout: p.stdout.String()}.output())
		}
	})

	p.watch(t, func() error {
		// Reading ends when the process exits: with EOF on macOS and with an error on Linux.
		_, _ = io.Copy(&p.stdout, tty)

		return p.cmd.Wait()
	})

	return &terminal{process: p, tty: tty}
}

// startEditor starts wsget in a terminal, connected to url, and waits until the request editor takes keys.
// See startTerminal for env.
func startEditor(t *testing.T, url string, env ...string) *terminal {
	t.Helper()

	term := startTerminal(t, env, url)

	// wsget opens the keyboard while it connects. Keys typed before that are echoed by the system and not noticed.
	term.waitUntil(t, "it opened the keyboard", term.isRaw)
	term.waitFor(t, showCursor)

	return term
}

// startEditorIn is startEditor with configDir as the config directory. It must not be empty: wsget would use ~/.wsget.
func startEditorIn(t *testing.T, configDir, url string) *terminal {
	t.Helper()

	if configDir == "" {
		t.Fatal("the config directory is empty")
	}

	return startEditor(t, url, "WSGET_CONFIG_DIR="+configDir)
}

// isRaw reports whether the terminal hands over every key at once, which is how wsget reads the keyboard.
func (term *terminal) isRaw() bool {
	settings, err := term.settings()

	return err == nil && settings.Lflag&unix.ICANON == 0
}

// settings returns the current settings of the terminal.
func (term *terminal) settings() (*unix.Termios, error) {
	conn, err := term.tty.SyscallConn()
	if err != nil {
		return nil, err
	}

	var (
		settings *unix.Termios
		getErr   error
	)

	if err := conn.Control(func(fd uintptr) {
		settings, getErr = unix.IoctlGetTermios(int(fd), getTermios)
	}); err != nil {
		return nil, err
	}

	return settings, getErr
}

// waitFor waits until the terminal shows want after the output matched by earlier calls.
func (term *terminal) waitFor(t *testing.T, want string) {
	t.Helper()

	term.waitUntil(t, "the terminal showed "+visible(want), func() bool {
		output := term.stdout.String()

		i := strings.Index(output[term.seen:], want)
		if i < 0 {
			return false
		}

		term.seen += i + len(want)

		return true
	})
}

// press sends keys to wsget in one write, so that the bytes of a special key arrive together.
func (term *terminal) press(t *testing.T, keys string) {
	t.Helper()

	if _, err := term.tty.WriteString(keys); err != nil {
		t.Fatalf("failed to type %q: %v", keys, err)
	}
}

// typeText types text, without line breaks, and waits until the terminal shows it.
func (term *terminal) typeText(t *testing.T, text string) {
	t.Helper()

	term.press(t, text)
	term.waitFor(t, text)
}

// submit types text and presses Enter.
func (term *terminal) submit(t *testing.T, text string) {
	t.Helper()

	term.typeText(t, text)
	term.pressEnter(t)
}

// pressEnter presses Enter in an editor, late enough after the last key not to be taken for a part of a paste.
// The caller must have waited until the terminal showed the effect of that key.
func (term *terminal) pressEnter(t *testing.T) {
	t.Helper()

	// The last key was handled before its effect was shown, so this gap is certain and not a guess.
	time.Sleep(pasteGap)
	term.press(t, keyEnter)
}

// open presses key in connection mode and waits until the editor it opens, which starts with prompt, takes keys.
func (term *terminal) open(t *testing.T, key, prompt string) {
	t.Helper()

	term.press(t, key)
	term.waitFor(t, prompt)
	term.waitFor(t, showCursor)
}

// waitForReply waits until the terminal shows reply as a text message from the server.
func (term *terminal) waitForReply(t *testing.T, reply string) {
	t.Helper()

	term.waitFor(t, "<-")
	term.waitFor(t, reply)
}
