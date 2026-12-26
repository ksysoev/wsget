package input

import (
	"sync"

	"github.com/ksysoev/wsget/pkg/core"
)

// Gate is a KeyHandler that stands in front of another one which takes no keys until its session runs.
// While it is closed it keeps the keys, so the keyboard is never blocked, and Ctrl+C interrupts at once.
// After Open it passes the keys on. OnKeyEvent must not be called concurrently with itself: the order of
// the keys would be undefined.
type Gate struct {
	next      KeyHandler
	interrupt func()
	pending   []core.KeyEvent
	mu        sync.Mutex
	// opened is set when Open is called: from then on Ctrl+C is a key like any other.
	opened bool
	// drained is set when next got all the pending keys: from then on keys go to it directly.
	drained bool
}

// NewGate creates a closed Gate.
// It takes next of type KeyHandler, which gets the keys once the gate is open, and interrupt, which is called
// for every Ctrl+C pressed before that. The interrupt function must not block.
func NewGate(next KeyHandler, interrupt func()) *Gate {
	return &Gate{
		next:      next,
		interrupt: interrupt,
	}
}

// OnKeyEvent takes a key from the keyboard.
// Before Open it never blocks: it calls the interrupt function for Ctrl+C and keeps any other key.
// After Open it passes the key to the next handler, and blocks as long as that handler does.
func (g *Gate) OnKeyEvent(event core.KeyEvent) {
	if g.hold(event) {
		return
	}

	g.next.OnKeyEvent(event)
}

// hold handles event if the next handler cannot get it yet.
// It returns false if the event has to be passed on.
func (g *Gate) hold(event core.KeyEvent) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	switch {
	case g.drained:
		return false
	case !g.opened && event.Key == core.KeyCtrlC:
		g.interrupt()
	default:
		g.pending = append(g.pending, event)
	}

	return true
}

// Open passes the kept keys to the next handler, in the order they were pressed, and lets later keys through.
// It returns when the next handler has got all the kept keys, so it blocks as long as that handler does.
func (g *Gate) Open() {
	for {
		events := g.takePending()
		if len(events) == 0 {
			return
		}

		for _, event := range events {
			g.next.OnKeyEvent(event)
		}
	}
}

// takePending marks the gate as open and returns the keys kept so far. If there are none, later keys go
// directly to the next handler.
func (g *Gate) takePending() []core.KeyEvent {
	g.mu.Lock()
	defer g.mu.Unlock()

	events := g.pending
	g.pending = nil
	g.opened = true
	g.drained = len(events) == 0

	return events
}
