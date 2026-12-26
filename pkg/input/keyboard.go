package input

import (
	"context"
	"fmt"
	"os"

	"github.com/eiannone/keyboard"
	"github.com/ksysoev/wsget/pkg/core"
)

const (
	KeyboardBufferSize = 10
	terminfoEnv        = "TERMINFO"
)

type KeyHandler interface {
	OnKeyEvent(event core.KeyEvent)
}

type Keyboard struct {
	handler KeyHandler
}

func NewKeyboard(handler KeyHandler) *Keyboard {
	return &Keyboard{
		handler: handler,
	}
}

// Open starts reading the keyboard, and keeps the first keys for Run. It returns an error if there is no terminal
// or its keys are not known. It may change the environment for a moment, so call it before starting goroutines.
func (k *Keyboard) Open() error {
	return openKeyboard(keyboard.Open)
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

func (k *Keyboard) Close() {
	keyboard.Close()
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
