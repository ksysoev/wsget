package input

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eiannone/keyboard"
	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
)

type mockKeyHandler struct {
	events []core.KeyEvent
}

func (m *mockKeyHandler) OnKeyEvent(event core.KeyEvent) {
	m.events = append(m.events, event)
}

func TestNewKeyboard(t *testing.T) {
	handler := &mockKeyHandler{}
	kb := NewKeyboard(handler)

	assert.NotNil(t, kb)
	assert.Equal(t, handler, kb.handler)
}

func TestKeyboard_Close(t *testing.T) {
	handler := &mockKeyHandler{}
	kb := NewKeyboard(handler)

	// Close should not panic
	assert.NotPanics(t, func() {
		kb.Close()
	})
}

func TestCloseKeyboard(t *testing.T) {
	tests := []struct {
		name string
		// closesOn is the call that closes the keyboard. Zero means that none does.
		closesOn  int
		buffered  int
		wantCalls int
	}{
		{name: "closed at once", closesOn: 1, wantCalls: 1},
		{name: "not noticed as open at first", closesOn: 3, wantCalls: 3},
		{name: "keys are left", closesOn: 3, buffered: KeyboardBufferSize, wantCalls: 3},
		{name: "never closed", buffered: KeyboardBufferSize, wantCalls: closeAttempts},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := make(chan keyboard.KeyEvent, KeyboardBufferSize)
			for range tt.buffered {
				events <- keyboard.KeyEvent{Rune: 'a'}
			}

			calls := 0

			// Like the library, it returns no error when it closes nothing.
			closeKeyboard(func() error {
				calls++
				if calls == tt.closesOn {
					close(events)
				}

				return nil
			}, events)

			assert.Equal(t, tt.wantCalls, calls)
		})
	}
}

func TestKeyboard_Run_NotOpen(t *testing.T) {
	kb := NewKeyboard(&mockKeyHandler{})

	assert.ErrorIs(t, kb.Run(t.Context()), errNotOpen)
}

func TestKeyboard_Run_ContextCancelled(t *testing.T) {
	kb := NewKeyboard(&mockKeyHandler{})
	kb.events = make(chan keyboard.KeyEvent)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assert.NoError(t, kb.Run(ctx))
}

func TestKeyboard_Run_ReadingFails(t *testing.T) {
	errRead := errors.New("read failed")
	events := make(chan keyboard.KeyEvent, 1)

	events <- keyboard.KeyEvent{Err: errRead}

	kb := NewKeyboard(&mockKeyHandler{})
	kb.events = events

	assert.ErrorIs(t, kb.Run(t.Context()), errRead)
}

func TestKeyboard_Run_JoinsPartsOfKey(t *testing.T) {
	const tick = time.Millisecond

	tests := []struct {
		name string
		want []core.KeyEvent
		gap  time.Duration
	}{
		{name: "the rest arrives in time", gap: sequenceGap - tick, want: []core.KeyEvent{{Key: core.KeyArrowDown}}},
		{name: "the rest is late", gap: sequenceGap + tick, want: []core.KeyEvent{{Key: core.KeyEsc, Rune: 'O'}, {Rune: 'B'}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				events := make(chan keyboard.KeyEvent, KeyboardBufferSize)
				handler := &mockKeyHandler{}
				kb := NewKeyboard(handler)
				kb.events = events

				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error)

				go func() { done <- kb.Run(ctx) }()

				events <- keyboard.KeyEvent{Key: keyboard.KeyEsc, Rune: 'O'}

				time.Sleep(tt.gap)

				events <- keyboard.KeyEvent{Rune: 'B'}

				synctest.Wait()
				cancel()

				assert.NoError(t, <-done)
				assert.Equal(t, tt.want, handler.events)
			})
		})
	}
}

func TestKeyboard_Run_PassesLoneEsc(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := make(chan keyboard.KeyEvent, KeyboardBufferSize)
		handler := &mockKeyHandler{}
		kb := NewKeyboard(handler)
		kb.events = events

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)

		go func() { done <- kb.Run(ctx) }()

		events <- keyboard.KeyEvent{Key: keyboard.KeyEsc}

		time.Sleep(sequenceGap)
		synctest.Wait()
		cancel()

		assert.NoError(t, <-done)
		assert.Equal(t, []core.KeyEvent{{Key: core.KeyEsc}}, handler.events)
	})
}

func TestOpenKeyboard(t *testing.T) {
	const dir = "/terminfo/of/another/terminal"

	errFirst := errors.New("first")
	errSecond := errors.New("second")

	tests := []struct {
		wantErr  error
		name     string
		terminfo string
		results  []error
		wantSeen []string
	}{
		{name: "opens at once", terminfo: dir, results: []error{nil}, wantSeen: []string{dir}},
		{name: "opens without TERMINFO", terminfo: dir, results: []error{errFirst, nil}, wantSeen: []string{dir, ""}},
		{
			name:     "fails without TERMINFO too",
			terminfo: dir,
			results:  []error{errFirst, errSecond},
			wantSeen: []string{dir, ""},
			wantErr:  errSecond,
		},
		{name: "TERMINFO is not set", results: []error{errFirst}, wantSeen: []string{""}, wantErr: errFirst},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TERMINFO", tt.terminfo)

			var seen []string

			err := openKeyboard(func() error {
				seen = append(seen, os.Getenv("TERMINFO"))

				return tt.results[len(seen)-1]
			})

			assert.Equal(t, tt.wantErr, err)
			assert.Equal(t, tt.wantSeen, seen)
			assert.Equal(t, tt.terminfo, os.Getenv("TERMINFO"))
		})
	}
}

// TestKeyCodes checks the keys of the core package against the library: Run passes its codes on as they are.
func TestKeyCodes(t *testing.T) {
	tests := []struct {
		name string
		key  core.Key
		want keyboard.Key
	}{
		{name: "Esc", key: core.KeyEsc, want: keyboard.KeyEsc},
		{name: "Ctrl+B", key: core.KeyCtrlB, want: keyboard.KeyCtrlB},
		{name: "Ctrl+C", key: core.KeyCtrlC, want: keyboard.KeyCtrlC},
		{name: "Ctrl+D", key: core.KeyCtrlD, want: keyboard.KeyCtrlD},
		{name: "Ctrl+L", key: core.KeyCtrlL, want: keyboard.KeyCtrlL},
		{name: "Ctrl+R", key: core.KeyCtrlR, want: keyboard.KeyCtrlR},
		{name: "Ctrl+S", key: core.KeyCtrlS, want: keyboard.KeyCtrlS},
		{name: "Ctrl+U", key: core.KeyCtrlU, want: keyboard.KeyCtrlU},
		{name: "Enter", key: core.KeyEnter, want: keyboard.KeyEnter},
		{name: "Space", key: core.KeySpace, want: keyboard.KeySpace},
		{name: "Tab", key: core.KeyTab, want: keyboard.KeyTab},
		{name: "Backspace", key: core.KeyBackspace, want: keyboard.KeyBackspace},
		{name: "Backspace on macOS", key: core.MacBackspace2, want: keyboard.KeyBackspace2},
		{name: "Alt+Backspace", key: core.KeyAltBackspace, want: keyboard.KeyCtrlW},
		{name: "Delete", key: core.KeyDelete, want: keyboard.KeyDelete},
		{name: "Home", key: core.KeyHome, want: keyboard.KeyHome},
		{name: "End", key: core.KeyEnd, want: keyboard.KeyEnd},
		{name: "Left", key: core.KeyArrowLeft, want: keyboard.KeyArrowLeft},
		{name: "Right", key: core.KeyArrowRight, want: keyboard.KeyArrowRight},
		{name: "Up", key: core.KeyArrowUp, want: keyboard.KeyArrowUp},
		{name: "Down", key: core.KeyArrowDown, want: keyboard.KeyArrowDown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, core.Key(tt.want), tt.key)
		})
	}
}
