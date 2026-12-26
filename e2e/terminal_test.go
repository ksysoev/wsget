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
	keyCtrlC = "\x03"
	keyCtrlD = "\x04"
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

// isRaw reports whether the terminal hands over every key at once, which is how wsget reads the keyboard.
func (term *terminal) isRaw() bool {
	conn, err := term.tty.SyscallConn()
	if err != nil {
		return false
	}

	raw := false

	err = conn.Control(func(fd uintptr) {
		settings, err := unix.IoctlGetTermios(int(fd), getTermios)
		raw = err == nil && settings.Lflag&unix.ICANON == 0
	})

	return err == nil && raw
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

// submit types text and presses Enter, late enough after the text not to be taken for a part of a paste.
func (term *terminal) submit(t *testing.T, text string) {
	t.Helper()

	term.typeText(t, text)
	// The last key was handled before its text was shown, so this gap is certain and not a guess.
	time.Sleep(pasteGap)
	term.press(t, keyEnter)
}
