package input

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/eiannone/keyboard"
	"github.com/ksysoev/wsget/pkg/core"
)

const (
	KeyboardBufferSize = 10
	ttyPath            = "/dev/tty"
	// sequenceGap is how long the rest of a special key may take to arrive after its first part.
	// A lone Esc is handled only after it, so it must be too short to notice.
	sequenceGap = 50 * time.Millisecond
	// closeAttempts is how often Close asks the library to close the keyboard. A failed attempt takes a millisecond,
	// so Close gives up after about a second. On a busy machine a few attempts are enough.
	closeAttempts = 1000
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
	// events are the keys that the library reads. It is nil until tryOpen succeeds.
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
// or its keys are not known. It may change the environment for a moment, so call it before starting goroutines.
// In some terminals, such as tmux and Ghostty, it also turns on application mode for the arrow keys, until Close.
func (k *Keyboard) Open() error {
	return openKeyboard(k.tryOpen)
}

// tryOpen opens the keyboard with the terminfo entry that the environment leads to at the moment.
func (k *Keyboard) tryOpen() error {
	// The terminal is written to only while the library does not read it. On macOS, opening it a second time
	// turns off the signal that tells the library about new keys.
	if needsApplicationKeys() {
		if err := writeToTerminal(applicationCursorKeys); err != nil {
			return fmt.Errorf("failed to set the mode of the arrow keys: %w", err)
		}

		k.applicationKeys = true
	}

	// Run must not call GetKeys for the channel: on a busy machine the library does not notice in time that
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
// A special key that arrives in parts is passed on as one key, so Esc waits for a moment for what may follow it.
func (k *Keyboard) Run(ctx context.Context) error {
	if k.events == nil {
		return errNotOpen
	}

	var (
		joiner sequenceJoiner
		// gap fires when the rest of a special key is late. It is nil while the joiner keeps nothing.
		gap <-chan time.Time
	)

	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-k.events:
			if e.Err != nil {
				return e.Err
			}

			k.handle(joiner.next(core.KeyEvent{Key: core.Key(e.Key), Rune: e.Rune}))

			gap = nil
			if joiner.pending() {
				gap = time.After(sequenceGap)
			}
		case <-gap:
			gap = nil

			// On a busy machine the rest may have arrived although the time is over.
			if len(k.events) == 0 {
				k.handle(joiner.flush())
			}
		}
	}
}

// handle passes events to the handler, in order.
func (k *Keyboard) handle(events []core.KeyEvent) {
	for _, event := range events {
		k.handler.OnKeyEvent(event)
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

// closeKeyboard calls closeLibrary until events is closed, which the library does once it has restored the terminal.
// The result of closeLibrary does not tell that: on a busy machine the library does not notice in time that
// the keyboard is open, and returns no error although it closed nothing.
// It gives up after closeAttempts calls, so that a library that never closes the keyboard cannot stop the exit.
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
// That function searches only the directory in TERMINFO if it is set, but the directory may lack the current terminal:
// Ghostty, for example, sets it to a directory with only its own entries, and tmux inside it changes TERM.
// So if open fails, it is called once more without TERMINFO, which makes it search the other standard directories.
// TERMINFO has its original value again when openKeyboard returns. The error is that of the last call.
func openKeyboard(open func() error) (err error) {
	err = open()
	if err == nil {
		return nil
	}

	dir := os.Getenv(terminfoEnv)
	if dir == "" {
		return err
	}

	if unsetErr := os.Unsetenv(terminfoEnv); unsetErr != nil {
		return err
	}

	defer func() {
		if setErr := os.Setenv(terminfoEnv, dir); setErr != nil && err == nil {
			err = fmt.Errorf("failed to restore %s: %w", terminfoEnv, setErr)
		}
	}()

	return open()
}
