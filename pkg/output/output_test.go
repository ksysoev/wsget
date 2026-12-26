package output

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errGone is the error of a reader that has gone away.
var errGone = errors.New("reader is gone")

// newTestLimit returns a limit of a new session and the function that cancels the session.
func newTestLimit(t *testing.T) (*Limit, context.Context, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	return NewLimit(ctx, cancel), ctx, cancel
}

// newPipe returns the two ends of a pipe that holds nothing, so a write blocks until it is read.
func newPipe(t *testing.T) (*io.PipeReader, *io.PipeWriter) {
	t.Helper()

	r, w := io.Pipe()

	t.Cleanup(func() { _ = r.Close() })

	return r, w
}

// readAfter reads size bytes from r after a delay and returns the channel that gets them.
func readAfter(r io.Reader, delay time.Duration, size int) <-chan string {
	got := make(chan string, 1)

	go func() {
		time.Sleep(delay)

		data := make([]byte, size)
		n, _ := io.ReadFull(r, data)

		got <- string(data[:n])
	}()

	return got
}

func TestWriter_WaitsForSlowReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, ctx, _ := newTestLimit(t)
		r, w := newPipe(t)
		got := readAfter(r, time.Hour, len("hello"))

		n, err := limit.Writer(w).Write([]byte("hello"))

		require.NoError(t, err)
		assert.Equal(t, len("hello"), n)
		assert.Equal(t, "hello", <-got)
		assert.False(t, limit.Dropped())
		assert.NoError(t, ctx.Err())
	})
}

func TestWriter_BlockedWriteEndsAfterInterruption(t *testing.T) {
	const pause = 5 * time.Second

	tests := []struct {
		interrupt func(limit *Limit, cancel context.CancelFunc)
		name      string
		// delay is the time from the start of the write to the interruption.
		delay time.Duration
	}{
		{name: "cancelled before the write", interrupt: func(_ *Limit, cancel context.CancelFunc) { cancel() }},
		{name: "started before the write", interrupt: func(limit *Limit, _ context.CancelFunc) { limit.Start() }},
		{name: "cancelled during the write", delay: pause, interrupt: func(_ *Limit, cancel context.CancelFunc) { cancel() }},
		{name: "started during the write", delay: pause, interrupt: func(limit *Limit, _ context.CancelFunc) { limit.Start() }},
		{
			name:  "started twice",
			delay: pause,
			interrupt: func(limit *Limit, _ context.CancelFunc) {
				limit.Start()
				time.Sleep(DrainTime / 2)
				limit.Start()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limit, ctx, cancel := newTestLimit(t)
				_, w := newPipe(t)

				if tt.delay == 0 {
					tt.interrupt(limit, cancel)
					synctest.Wait()
				} else {
					time.AfterFunc(tt.delay, func() { tt.interrupt(limit, cancel) })
				}

				begun := time.Now()
				_, err := limit.Writer(w).Write([]byte("hello"))

				require.ErrorIs(t, err, ErrDropped)
				assert.Equal(t, tt.delay+DrainTime, time.Since(begun))
				assert.True(t, limit.Dropped())
				assert.Error(t, ctx.Err(), "the session goes on")
			})
		})
	}
}

func TestWriter_ReaderTakesRestInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, _, cancel := newTestLimit(t)
		r, w := newPipe(t)
		out := limit.Writer(w)

		cancel()
		synctest.Wait()

		for _, text := range []string{"one", "two"} {
			got := readAfter(r, DrainTime/3, len(text))

			_, err := out.Write([]byte(text))

			require.NoError(t, err)
			assert.Equal(t, text, <-got)
		}

		assert.False(t, limit.Dropped())
	})
}

func TestWriter_WritersShareTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, _, _ := newTestLimit(t)
		slow, slowOut := newPipe(t)
		_, stalledOut := newPipe(t)

		limit.Start()

		begun := time.Now()
		got := readAfter(slow, DrainTime/2, 1)

		_, err := limit.Writer(slowOut).Write([]byte("1"))
		require.NoError(t, err)
		assert.Equal(t, "1", <-got)

		// Time without a write does not count.
		time.Sleep(time.Minute)

		_, err = limit.Writer(stalledOut).Write([]byte("2"))
		require.ErrorIs(t, err, ErrDropped)
		assert.Equal(t, DrainTime+time.Minute, time.Since(begun))
	})
}

func TestWriter_WaitsForAbandonedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, _, _ := newTestLimit(t)
		r, w := newPipe(t)
		out := limit.Writer(w)

		limit.Start()

		data := []byte("first")
		_, err := out.Write(data)
		require.ErrorIs(t, err, ErrDropped)

		// The write that was given up still has its own data.
		copy(data, "other")

		_, err = out.Write([]byte("lost"))
		require.ErrorIs(t, err, ErrDropped, "the time is used up")

		limit.Finish()

		begun := time.Now()
		_, err = out.Write([]byte("stalled"))
		require.ErrorIs(t, err, ErrDropped)
		assert.Equal(t, finishTime, time.Since(begun))

		// The reader is back.
		limit.Finish()

		got := readAfter(r, finishTime/2, len("first"+"last"))
		_, err = out.Write([]byte("last"))
		require.NoError(t, err)
		assert.Equal(t, "firstlast", <-got)
	})
}

func TestLimit_Stop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, _, cancel := newTestLimit(t)
		r, w := newPipe(t)
		out := limit.Writer(w)

		limit.Start()
		time.AfterFunc(DrainTime/2, limit.Stop)

		got := readAfter(r, time.Hour, 1)
		_, err := out.Write([]byte("1"))
		require.NoError(t, err)
		assert.Equal(t, "1", <-got)

		// The next interruption has all the time again, and that of the session cannot be stopped.
		cancel()
		synctest.Wait()
		limit.Stop()

		begun := time.Now()
		_, err = out.Write([]byte("2"))
		require.ErrorIs(t, err, ErrDropped)
		assert.Equal(t, DrainTime, time.Since(begun))
	})
}

func TestLimit_Finish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, _, _ := newTestLimit(t)
		_, stalled := newPipe(t)

		var terminal bytes.Buffer

		screen := limit.Writer(&terminal)

		limit.Start()

		_, err := limit.Writer(stalled).Write([]byte("message"))
		require.ErrorIs(t, err, ErrDropped)

		_, err = screen.Write([]byte("message"))
		require.ErrorIs(t, err, ErrDropped, "the time is used up")

		limit.Finish()

		_, err = screen.Write([]byte("cursor"))
		require.NoError(t, err)
		assert.Equal(t, "cursor", terminal.String())

		// Another pipe: writes to the same one wait for a lock, which stops the clock of the test.
		_, stalledToo := newPipe(t)

		begun := time.Now()
		_, err = limit.Writer(stalledToo).Write([]byte("cursor"))
		require.ErrorIs(t, err, ErrDropped)
		assert.Equal(t, finishTime, time.Since(begun))
	})
}

func TestLimit_FinishWithoutInterruption(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit, _, _ := newTestLimit(t)
		r, w := newPipe(t)

		limit.Finish()

		got := readAfter(r, time.Hour, 1)
		_, err := limit.Writer(w).Write([]byte("1"))
		require.NoError(t, err)
		assert.Equal(t, "1", <-got)
	})
}

func TestWriter_ReturnsErrorOfOutput(t *testing.T) {
	limit, _, _ := newTestLimit(t)
	r, w := newPipe(t)
	require.NoError(t, r.CloseWithError(errGone))

	_, err := limit.Writer(w).Write([]byte("hello"))

	require.ErrorIs(t, err, errGone)
	assert.False(t, limit.Dropped())
}

func TestWriter_EmptyWrite(t *testing.T) {
	limit, _, _ := newTestLimit(t)
	_, w := newPipe(t)

	n, err := limit.Writer(w).Write(nil)

	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestWriter_Fd(t *testing.T) {
	limit, _, _ := newTestLimit(t)

	assert.Equal(t, os.Stdout.Fd(), limit.Writer(os.Stdout).Fd())
	assert.Equal(t, noFd, limit.Writer(&bytes.Buffer{}).Fd())
}
