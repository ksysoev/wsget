// Package output keeps a reader that has stalled from blocking the end of a session.
//
// A write to a pipe blocks while the pipe is full, and Go cannot interrupt it on every system: a named pipe on macOS,
// for example, has no write deadlines. So a Writer leaves the write to a goroutine and stops waiting for it when the
// Limit it belongs to runs out. The time counts only once the session is interrupted; before that, a Writer waits
// for a slow reader as long as it takes.
package output

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	// DrainTime is how long, in total, the readers of an interrupted session may take for the output that is left.
	DrainTime = time.Second
	// finishTime is how long the readers may take for what is written after Finish.
	finishTime = 500 * time.Millisecond
	// noFd is the descriptor of a writer that has none. No file has it.
	noFd = ^uintptr(0)
)

// ErrDropped is returned by Writer.Write for output that was not written, or only in part, because its reader did
// not take it in time after the session was interrupted.
var ErrDropped = errors.New("output dropped: its reader does not take it")

// Limit is the time that all writers of a session together may wait for their readers once the session is
// interrupted. Only the time spent in writes counts. Create it with NewLimit.
type Limit struct {
	ctx    context.Context
	cancel context.CancelFunc
	// expired is closed when the time is used up.
	expired chan struct{}
	// timer runs while the limit is started and a write is in progress. It is nil otherwise.
	timer *time.Timer
	// resumed is when timer was started.
	resumed time.Time
	// left is the time that is not used up yet.
	left time.Duration
	// writing is the number of writes in progress.
	writing int
	mu      sync.Mutex
	started bool
	dropped bool
}

// NewLimit creates a Limit for a session.
// It takes ctx of type context.Context, whose cancellation interrupts the session and starts the limit, and cancel,
// which must cancel ctx. It is called when output is dropped, so that the session ends however it was interrupted.
func NewLimit(ctx context.Context, cancel context.CancelFunc) *Limit {
	l := &Limit{
		ctx:     ctx,
		cancel:  cancel,
		expired: make(chan struct{}),
	}

	context.AfterFunc(ctx, l.Start)

	return l
}

// Writer returns a writer that passes everything on to out and waits for it no longer than the limit allows.
func (l *Limit) Writer(out io.Writer) *Writer {
	return &Writer{out: out, limit: l}
}

// Start tells that the session was interrupted: from now on, writes have DrainTime in total, those in progress
// included. It does nothing if the limit is started already.
func (l *Limit) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.started {
		return
	}

	l.started = true
	l.allow(DrainTime)
}

// Stop tells that the session goes on after all, so writes wait for their readers again as long as it takes.
// It does nothing once the context of the session is cancelled.
func (l *Limit) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.ctx.Err() != nil {
		return
	}

	l.pause()
	l.reopen()
	l.started = false
}

// Finish gives a short time of its own to what is written after the output of the session, such as the codes that
// restore the terminal. Without it, a stalled reader of one writer would leave no time for the others.
// It does nothing if the limit is not started.
func (l *Limit) Finish() {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.started {
		l.allow(finishTime)
	}
}

// Dropped reports whether any output was dropped.
func (l *Limit) Dropped() bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.dropped
}

// allow replaces the time that is left with d. The caller must hold the lock.
func (l *Limit) allow(d time.Duration) {
	l.pause()

	l.reopen()
	l.left = d
	l.resume()
}

// reopen lets writes begin again if the time was used up. The caller must hold the lock.
func (l *Limit) reopen() {
	if l.isExpired() {
		l.expired = make(chan struct{})
	}
}

// isExpired reports whether the time is used up. The caller must hold the lock.
func (l *Limit) isExpired() bool {
	select {
	case <-l.expired:
		return true
	default:
		return false
	}
}

// resume lets the time run if the limit is started and a write is in progress. The caller must hold the lock.
func (l *Limit) resume() {
	if !l.started || l.writing == 0 || l.timer != nil || l.isExpired() {
		return
	}

	l.resumed = time.Now()

	var timer *time.Timer

	// The function waits for the lock, so timer is set when it reads it.
	timer = time.AfterFunc(l.left, func() {
		l.mu.Lock()
		defer l.mu.Unlock()

		// The timer may have been stopped too late.
		if l.timer == timer {
			l.timer = nil
			close(l.expired)
		}
	})
	l.timer = timer
}

// pause stops the time and keeps what is left of it. The caller must hold the lock.
func (l *Limit) pause() {
	if l.timer == nil {
		return
	}

	l.timer.Stop()
	l.timer = nil
	l.left -= time.Since(l.resumed)
}

// begin registers a write. It returns the channel that is closed when the write may not wait any longer.
func (l *Limit) begin() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.writing++
	l.resume()

	return l.expired
}

// end removes a write registered by begin.
func (l *Limit) end() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.writing--
	if l.writing == 0 {
		l.pause()
	}
}

// drop records that output was dropped and cancels the session.
func (l *Limit) drop() {
	l.mu.Lock()
	l.dropped = true
	l.mu.Unlock()

	l.cancel()
}

// Writer is an io.Writer whose writes end when its Limit runs out, even if the underlying writer blocks.
// Create it with Limit.Writer.
type Writer struct {
	out   io.Writer
	limit *Limit
	// abandoned gets the result of a write that was given up while it was in progress. It is nil if there is none.
	abandoned <-chan result
	mu        sync.Mutex
}

// result is what a write to the underlying writer returned.
type result struct {
	err error
	n   int
}

// Write writes p to the underlying writer and waits until that is done.
// It returns the result of the underlying writer. If the limit runs out first, it returns ErrDropped. A part of p may
// be written then, also after Write has returned. The next write waits for that one, within the limit.
// Concurrent writes are done one after the other.
func (w *Writer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	expired := w.limit.begin()
	defer w.limit.end()

	if w.abandoned != nil {
		res, ok := wait(w.abandoned, expired)
		if !ok {
			return 0, w.drop()
		}

		w.abandoned = nil

		if res.err != nil {
			return 0, res.err
		}
	}

	select {
	case <-expired:
		return 0, w.drop()
	default:
	}

	// Buffered, so the goroutine ends when the write does. It has its own copy of p: the caller may change p once
	// Write has returned.
	done := make(chan result, 1)
	data := bytes.Clone(p)

	go func() {
		n, err := w.out.Write(data)
		done <- result{n: n, err: err}
	}()

	res, ok := wait(done, expired)
	if !ok {
		w.abandoned = done

		return 0, w.drop()
	}

	return res.n, res.err
}

// wait returns the result of a write. It returns false if expired is closed before the write is done.
func wait(done <-chan result, expired <-chan struct{}) (result, bool) {
	select {
	case res := <-done:
		return res, true
	case <-expired:
	}

	// The write may have ended at the same moment.
	select {
	case res := <-done:
		return res, true
	default:
		return result{}, false
	}
}

// drop records that output was dropped and returns ErrDropped.
func (w *Writer) drop() error {
	w.limit.drop()

	return ErrDropped
}

// Fd returns the file descriptor of the underlying writer, so that a terminal is recognised.
// If the writer has none, it returns a descriptor that is not valid.
func (w *Writer) Fd() uintptr {
	if f, ok := w.out.(interface{ Fd() uintptr }); ok {
		return f.Fd()
	}

	return noFd
}
