package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// errCtrlC ends an operation that was running, or about to run, when Ctrl+C was pressed.
// It wraps ErrExit: the session ends the way it was asked to.
var errCtrlC = fmt.Errorf("interrupted by Ctrl+C: %w", ErrExit)

// keyQueue keeps the pressed keys, in order, until the run loop or an editor takes them.
// While an operation runs that takes no keys, Ctrl+C anywhere in the queue interrupts it.
// The zero value is an empty queue, ready to use.
type keyQueue struct {
	// interrupt ends the running operation. It is nil while there is none.
	interrupt func()
	// emptied is closed when the last pending key is taken. It is nil while nobody waits for that.
	emptied chan struct{}
	// limit is started while Ctrl+C is pending. It is nil if there is no limit.
	limit   OutputLimit
	pending []KeyEvent
	mu      sync.Mutex
	// taken is the last key that was taken.
	taken KeyEvent
	// delivering tells that a goroutine is handing over the pending keys.
	delivering bool
	// ended tells that the run is over, so a key that is taken no longer stops the limit.
	ended bool
}

// setLimit sets the limit that Ctrl+C starts. If Ctrl+C is already pending, it is started at once.
func (q *keyQueue) setLimit(limit OutputLimit) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.limit = limit

	if q.containsCtrlC() {
		q.startLimit()
	}
}

// startLimit starts the limit if there is one. The caller must hold the lock.
func (q *keyQueue) startLimit() {
	if q.limit != nil {
		q.limit.Start()
	}
}

// end tells that the run is over. It starts the limit, or keeps it started, if Ctrl+C is pending, or if the run was
// interrupted by a key and that key is Ctrl+C.
func (q *keyQueue) end(interrupted bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.ended = true

	if q.containsCtrlC() || interrupted && q.taken.Key == KeyCtrlC {
		q.startLimit()
	}
}

// push adds event to the queue. If the event is Ctrl+C, it interrupts the running operation and starts the limit for
// the output.
// It returns true if the caller has to start delivering the keys, because nobody does it yet.
func (q *keyQueue) push(event KeyEvent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.pending = append(q.pending, event)

	if event.Key == KeyCtrlC {
		q.startLimit()

		if q.interrupt != nil {
			q.interrupt()
		}
	}

	start := !q.delivering
	q.delivering = true

	return start
}

// deliver hands the pending keys over to out, in order, until none is left or done is closed.
// A key leaves the queue before the next one is offered, so Ctrl+C that was taken never interrupts
// an operation started by a later key.
func (q *keyQueue) deliver(out chan<- KeyEvent, done <-chan struct{}) {
	for event, ok := q.first(); ok; event, ok = q.next() {
		select {
		case out <- event:
		case <-done:
			return
		}
	}
}

// first returns the oldest pending key and leaves it in the queue. It returns false if there is none.
func (q *keyQueue) first() (KeyEvent, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.head()
}

// next removes the oldest pending key and returns the one after it, as first does.
// Ctrl+C that was taken stops the limit for the output: it may only close the fuzzy search. If it ends the run, end
// starts the limit again.
func (q *keyQueue) next() (KeyEvent, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.taken = q.pending[0]
	q.pending = q.pending[1:]

	if q.taken.Key == KeyCtrlC && q.limit != nil && !q.ended && !q.containsCtrlC() {
		q.limit.Stop()
	}

	return q.head()
}

// head returns the oldest pending key. If there is none, it ends the delivery and returns false.
// The caller must hold the lock.
func (q *keyQueue) head() (KeyEvent, bool) {
	if len(q.pending) == 0 {
		q.pending = nil
		q.delivering = false

		if q.emptied != nil {
			close(q.emptied)
			q.emptied = nil
		}

		return KeyEvent{}, false
	}

	return q.pending[0], true
}

// waitEmpty waits until all the pending keys are taken or done is closed.
func (q *keyQueue) waitEmpty(done <-chan struct{}) {
	q.mu.Lock()

	if len(q.pending) == 0 {
		q.mu.Unlock()
		return
	}

	if q.emptied == nil {
		q.emptied = make(chan struct{})
	}

	emptied := q.emptied
	q.mu.Unlock()

	select {
	case <-emptied:
	case <-done:
	}
}

// onCtrlC sets the function that is called when Ctrl+C is pressed, or nil for none. It must not block.
// If Ctrl+C is already pending, the function is called at once.
func (q *keyQueue) onCtrlC(interrupt func()) {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.interrupt = interrupt

	if interrupt != nil && q.containsCtrlC() {
		interrupt()
	}
}

// hasCtrlC reports whether Ctrl+C was pressed and not taken by anyone yet.
func (q *keyQueue) hasCtrlC() bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	return q.containsCtrlC()
}

// containsCtrlC is hasCtrlC for a caller that holds the lock.
func (q *keyQueue) containsCtrlC() bool {
	return slices.ContainsFunc(q.pending, func(event KeyEvent) bool { return event.Key == KeyCtrlC })
}

// interruptible runs an operation that takes no keys, such as a wait, so that Ctrl+C ends it.
// It takes ctx of type context.Context, the context of the session, and operation, which must return soon
// after the context it gets is cancelled.
// It returns errCtrlC, without running the operation, if Ctrl+C was pressed before it and not taken by
// anyone yet, and also if the operation failed after Ctrl+C was pressed. In every other case it returns the
// result of the operation: one that succeeded keeps its result, and the pending Ctrl+C ends what follows.
func (c *CLI) interruptible(ctx context.Context, operation func(ctx context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	c.keys.onCtrlC(func() { cancel(errCtrlC) })
	defer c.keys.onCtrlC(nil)

	if errors.Is(context.Cause(ctx), errCtrlC) {
		return errCtrlC
	}

	err := operation(ctx)
	if err != nil && errors.Is(context.Cause(ctx), errCtrlC) {
		return errCtrlC
	}

	return err
}
