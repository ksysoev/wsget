package input

import (
	"testing"
	"time"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
)

// chanKeyHandler is a KeyHandler that blocks until the test takes the key, as the CLI does.
type chanKeyHandler chan core.KeyEvent

func (h chanKeyHandler) OnKeyEvent(event core.KeyEvent) {
	h <- event
}

func runes(text string) []core.KeyEvent {
	events := make([]core.KeyEvent, 0, len(text))
	for _, r := range text {
		events = append(events, core.KeyEvent{Rune: r})
	}

	return events
}

func TestGate_KeepsKeysUntilOpen(t *testing.T) {
	handler := &mockKeyHandler{}
	gate := NewGate(handler, func() { t.Error("unexpected interrupt") })

	typed := append(runes("abc"),
		core.KeyEvent{Key: core.KeyEsc}, core.KeyEvent{Key: core.KeyCtrlD}, core.KeyEvent{Key: core.KeyEnter})
	for _, event := range typed {
		gate.OnKeyEvent(event)
	}

	assert.Empty(t, handler.events)

	gate.Open()
	assert.Equal(t, typed, handler.events)

	later := core.KeyEvent{Key: core.KeyCtrlC}
	gate.OnKeyEvent(later)
	assert.Equal(t, append(typed, later), handler.events)
}

func TestGate_CtrlCInterruptsBeforeOpen(t *testing.T) {
	handler := &mockKeyHandler{}
	interrupts := 0
	gate := NewGate(handler, func() { interrupts++ })

	gate.OnKeyEvent(core.KeyEvent{Rune: 'a'})
	assert.Zero(t, interrupts)

	gate.OnKeyEvent(core.KeyEvent{Key: core.KeyCtrlC})
	assert.Equal(t, 1, interrupts)
	assert.Empty(t, handler.events)
}

func TestGate_KeysPressedWhileOpeningKeepOrder(t *testing.T) {
	handler := make(chanKeyHandler)
	gate := NewGate(handler, func() { t.Error("unexpected interrupt") })

	for _, event := range runes("ab") {
		gate.OnKeyEvent(event)
	}

	opened := make(chan struct{})

	go func() {
		defer close(opened)

		gate.Open()
	}()

	take := func() core.KeyEvent {
		select {
		case event := <-handler:
			return event
		case <-time.After(5 * time.Second):
			t.Fatal("the handler got no key")

			return core.KeyEvent{}
		}
	}

	// The gate is open now, but the handler has not got "b" yet: the next keys must wait for it.
	first := take()

	gate.OnKeyEvent(core.KeyEvent{Rune: 'c'})
	gate.OnKeyEvent(core.KeyEvent{Key: core.KeyCtrlC})

	got := []core.KeyEvent{first, take(), take(), take()}

	assert.Equal(t, append(runes("abc"), core.KeyEvent{Key: core.KeyCtrlC}), got)

	<-opened
}
