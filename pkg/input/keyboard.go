package input

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/input/keyboard"
)

const (
	KeyboardBufferSize = 10
	ttyPath            = "/dev/tty"
	// closeAttempts is how often Close asks the keyboard package to close the keyboard. A failed attempt takes a millisecond,
	// so Close gives up after about a second. On a busy machine a few attempts are enough.
	closeAttempts = 1000
	// fallbackTerm is the terminal whose keys are used if the current one is not known. The keyboard package has them built in.
	fallbackTerm = "xterm"
)

// errNotOpen is returned by Run if the keyboard was not opened before.
var errNotOpen = errors.New("the keyboard is not open")

// The codes that switch the arrow keys of a terminal: it sends "ESC O A" for Up in application mode
// and "ESC [ A" in normal mode.
const (
	applicationCursorKeys = "\x1b[?1h"
	normalCursorKeys      = "\x1b[?1l"
)

type KeyHandler interface {
	OnKeyEvent(event core.KeyEvent)
}

type Keyboard struct {
	handler KeyHandler
	// events are the keys that the keyboard package reads. It is nil until tryOpen succeeds.
	events <-chan keyboard.KeyEvent
	// applicationKeys tells that tryOpen turned application mode on, so Close has to turn it off.
	applicationKeys bool
}

func NewKeyboard(handler KeyHandler) *Keyboard {
	return &Keyboard{
		handler: handler,
	}
}

// Open starts reading the keyboard, and keeps the first keys for Run. It returns an error if there is no terminal
// or its description is damaged or not set. If there is no description of the terminal, it uses the keys of xterm
// and writes a warning to warnings. It may change the environment for a moment, so call it before starting goroutines.
// In some terminals, such as tmux and Ghostty, it also turns on application mode for the arrow keys, until Close.
func (k *Keyboard) Open(warnings io.Writer) error {
	return openKeyboard(k.tryOpen, warnings)
}

// tryOpen opens the keyboard with the terminfo entry that the environment leads to at the moment.
func (k *Keyboard) tryOpen() error {
	// The terminal is written to only while the keyboard package does not read it. On macOS, opening it a second time
	// turns off the signal that tells the keyboard package about new keys.
	if needsApplicationKeys() {
		if err := writeToTerminal(applicationCursorKeys); err != nil {
			return fmt.Errorf("failed to set the mode of the arrow keys: %w", err)
		}

		k.applicationKeys = true
	}

	// Run must not call GetKeys for the channel: on a busy machine the keyboard package does not notice in time that
	// the keyboard is open and opens it again, which loses keys.
	events, err := keyboard.GetKeys(KeyboardBufferSize)
	if err != nil {
		k.resetCursorKeys()

		return err
	}

	k.events = events

	return nil
}

// Run passes the keys to the handler until ctx is cancelled or reading fails. Call Open first.
func (k *Keyboard) Run(ctx context.Context) error {
	if k.events == nil {
		return errNotOpen
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-k.events:
			if e.Err != nil {
				return e.Err
			}

			event := core.KeyEvent{Key: core.Key(e.Key), Rune: e.Rune}

			// Ctrl+Space has the code zero, so the editors would take it for a character.
			if event == (core.KeyEvent{}) {
				continue
			}

			k.handler.OnKeyEvent(event)
		}
	}
}

// Close stops reading the keyboard and gives the terminal its previous settings back.
// Call it after Run has returned: it drops the keys that are left.
func (k *Keyboard) Close() {
	if k.events != nil {
		closeKeyboard(keyboard.Close, k.events)
	}

	k.resetCursorKeys()
}

// closeKeyboard calls closeLibrary until events is closed, which the keyboard package does once it has restored the terminal.
// The result of closeLibrary does not tell that: on a busy machine the keyboard package does not notice in time that
// the keyboard is open, and returns no error although it closed nothing.
// It gives up after closeAttempts calls, so that a package that never closes the keyboard cannot stop the exit.
func closeKeyboard(closeLibrary func() error, events <-chan keyboard.KeyEvent) {
	for range closeAttempts {
		_ = closeLibrary()

		if drained(events) {
			return
		}
	}
}

// drained drops the keys that wait in events and reports whether events is closed.
func drained(events <-chan keyboard.KeyEvent) bool {
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
}

// resetCursorKeys turns application mode for the arrow keys off if tryOpen turned it on.
func (k *Keyboard) resetCursorKeys() {
	if !k.applicationKeys {
		return
	}

	// Nothing can be done about a terminal that is gone.
	_ = writeToTerminal(normalCursorKeys)
	k.applicationKeys = false
}

// writeToTerminal writes code to the controlling terminal, which stdout may not be.
func writeToTerminal(code string) error {
	tty, err := os.OpenFile(ttyPath, os.O_WRONLY, 0)
	if err != nil {
		return err
	}

	_, err = tty.WriteString(code)

	return errors.Join(err, tty.Close())
}

// openKeyboard calls open, which must read the description of the terminal the way keyboard.GetKeys does.
// If the terminal has no terminfo entry in any directory, it is called once more with the keys of xterm, which most
// terminals send. If that works, a warning that names the terminal goes to warnings.
func openKeyboard(open func() error, warnings io.Writer) error {
	err := openWithEntry(open)
	if !errors.Is(err, keyboard.ErrNoTerminfo) {
		return err
	}

	if err := withEnv(termEnv, fallbackTerm, open); err != nil {
		return err
	}

	// The session works without the warning, so a failure to write it does not matter.
	_, _ = fmt.Fprintf(warnings, "Warning: no terminfo entry for %q, some keys may not work\n", os.Getenv(termEnv))

	return nil
}

// openWithEntry calls open so that it finds the terminfo entry of the terminal in any of the standard directories.
// The function keyboard.GetKeys searches only the directory in TERMINFO if it is set, but the directory may lack
// the current terminal: Ghostty, for example, sets it to a directory with only its own entries, and tmux inside it
// changes TERM. So if open fails, it is called once more without TERMINFO, which makes it search the other directories.
// The error is that of the last call, unless that one found no entry: then the first error tells more, for example
// that the entry in TERMINFO is damaged.
func openWithEntry(open func() error) error {
	err := open()
	if err == nil || os.Getenv(terminfoEnv) == "" {
		return err
	}

	// The keyboard package takes an empty TERMINFO for one that is not set.
	if retryErr := withEnv(terminfoEnv, "", open); !errors.Is(retryErr, keyboard.ErrNoTerminfo) {
		return retryErr
	}

	return err
}

// withEnv calls run while the environment variable name, which must be set, has the given value.
// The variable has its original value again when withEnv returns.
func withEnv(name, value string, run func() error) (err error) {
	original := os.Getenv(name)

	if err := os.Setenv(name, value); err != nil {
		return fmt.Errorf("failed to change %s: %w", name, err)
	}

	defer func() {
		if setErr := os.Setenv(name, original); setErr != nil && err == nil {
			err = fmt.Errorf("failed to restore %s: %w", name, setErr)
		}
	}()

	return run()
}
