package input

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/eiannone/keyboard"
	"github.com/ksysoev/wsget/pkg/core"
)

const (
	KeyboardBufferSize = 10
	terminfoEnv        = "TERMINFO"
	termEnv            = "TERM"
	ttyPath            = "/dev/tty"
)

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
	// applicationKeys tells that Open turned application mode on, so Close has to turn it off.
	applicationKeys bool
}

func NewKeyboard(handler KeyHandler) *Keyboard {
	return &Keyboard{
		handler: handler,
	}
}

// Open starts reading the keyboard, and keeps the first keys for Run. It returns an error if there is no terminal
// or its keys are not known. It may change the environment for a moment, so call it before starting goroutines.
// In tmux and screen it also turns on application mode for the arrow keys, until Close.
func (k *Keyboard) Open() error {
	// The terminal is written to only while the library does not read it. On macOS, opening it a second time
	// turns off the signal that tells the library about new keys.
	if needsApplicationKeys(os.Getenv(termEnv)) {
		if err := writeToTerminal(applicationCursorKeys); err != nil {
			return fmt.Errorf("failed to set the mode of the arrow keys: %w", err)
		}

		k.applicationKeys = true
	}

	if err := openKeyboard(keyboard.Open); err != nil {
		k.resetCursorKeys()

		return err
	}

	return nil
}

// Run passes the keys to the handler until ctx is cancelled or reading fails. Call Open first.
func (k *Keyboard) Run(ctx context.Context) error {
	keysEvents, err := keyboard.GetKeys(KeyboardBufferSize)
	if err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-keysEvents:
			if e.Err != nil {
				return e.Err
			}

			event := core.KeyEvent{Key: core.Key(e.Key), Rune: e.Rune}
			k.handler.OnKeyEvent(event)
		}
	}
}

// Close stops reading the keyboard and gives the terminal its previous settings back.
func (k *Keyboard) Close() {
	_ = keyboard.Close()

	k.resetCursorKeys()
}

// resetCursorKeys turns application mode for the arrow keys off if Open turned it on.
func (k *Keyboard) resetCursorKeys() {
	if !k.applicationKeys {
		return
	}

	// Nothing can be done about a terminal that is gone.
	_ = writeToTerminal(normalCursorKeys)
	k.applicationKeys = false
}

// needsApplicationKeys tells whether the keyboard library knows the arrow keys of the terminal named term only
// by what it sends in application mode. This is so for tmux and screen, also with a suffix, as in "tmux-256color".
// The mode must stay off if the library expects the sequences of normal mode, as it does for xterm. It may also do
// so for a name with a dot, such as "screen.putty": that depends on the terminfo entry, so the mode is off for them.
func needsApplicationKeys(term string) bool {
	if strings.Contains(term, ".") {
		return false
	}

	name, _, _ := strings.Cut(term, "-")

	return name == "tmux" || name == "screen"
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

// openKeyboard calls open, which must read the description of the terminal the way keyboard.Open does.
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
