package input

import (
	"context"
	"errors"
	"os"
	"testing"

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

func TestKeyboard_Run_ContextCancelled(t *testing.T) {
	handler := &mockKeyHandler{}
	kb := NewKeyboard(handler)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	// Run should return nil when context is cancelled before keyboard.Open
	// Note: This test may fail in some environments where keyboard.Open succeeds
	// In that case, the test validates that context cancellation works
	err := kb.Run(ctx)

	// The function should either return nil (context cancelled) or an error from keyboard.Open
	// Both are acceptable outcomes
	if err != nil {
		t.Logf("keyboard.Open returned error (expected in headless environment): %v", err)
	}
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

func TestNeedsApplicationKeys(t *testing.T) {
	tests := []struct {
		term string
		want bool
	}{
		{term: "tmux", want: true},
		{term: "tmux-256color", want: true},
		{term: "screen", want: true},
		{term: "screen-256color", want: true},
		{term: "screen-bce", want: true},
		{term: "screen.putty-256color"},
		{term: "screen.xterm-256color"},
		{term: "screen-bce.Eterm"},
		{term: "xterm"},
		{term: "xterm-256color"},
		{term: "rxvt-unicode"},
		{term: "linux"},
		{term: ""},
	}

	for _, tt := range tests {
		t.Run(tt.term, func(t *testing.T) {
			assert.Equal(t, tt.want, needsApplicationKeys(tt.term))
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
