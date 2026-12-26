package core

import (
	"context"
	"fmt"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ksysoev/wsget/pkg/output"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// blockingOutput is a writer that blocks after its first writes until the test ends.
type blockingOutput struct {
	release <-chan struct{}
	written string
	// free is the number of writes that do not block.
	free int
	mu   sync.Mutex
}

// Write blocks unless there are free writes left.
func (o *blockingOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.free == 0 {
		<-o.release

		return 0, io.ErrClosedPipe
	}

	o.free--
	o.written += string(p)

	return len(p), nil
}

// blockedSession is a CLI whose outputs are limited like those of a real session.
type blockedSession struct {
	cli    *CLI
	limit  *output.Limit
	ctx    context.Context
	cancel context.CancelFunc
}

// newBlockedSession creates a session that writes to stdout and prints a message with Print and PrintToFile.
func newBlockedSession(t *testing.T, stdout io.Writer) *blockedSession {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	limit := output.NewLimit(ctx, cancel)

	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	factory := NewMockCommandFactory(t)
	factory.EXPECT().Create("print Response hello").Return(printBoth("hello"), nil).Maybe()
	factory.EXPECT().Create("exit").Return(executerFunc(func(ExecutionContext) (Executer, error) {
		return nil, ErrExit
	}), nil).Maybe()

	cli := NewCLI(factory, wsConn, limit.Writer(stdout), editor, NewMockFormater(t))

	return &blockedSession{cli: cli, limit: limit, ctx: ctx, cancel: cancel}
}

// printBoth returns a command that writes text to both outputs, like the print command.
func printBoth(text string) Executer {
	return executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		if err := exCtx.Print(text); err != nil {
			return nil, fmt.Errorf("fail to print message: %w", err)
		}

		return nil, exCtx.PrintToFile(text)
	})
}

func TestCLI_Run_InterruptEndsBlockedWrite(t *testing.T) {
	const unlimited = 1000

	interrupts := []struct {
		press func(s *blockedSession)
		name  string
	}{
		{name: "cancelled session", press: func(s *blockedSession) { s.cancel() }},
		{name: "Ctrl+C", press: func(s *blockedSession) { s.cli.OnKeyEvent(ctrlC) }},
		{name: "Ctrl+C after other keys", press: func(s *blockedSession) {
			s.cli.OnKeyEvent(KeyEvent{Key: KeyEnter})
			s.cli.OnKeyEvent(ctrlC)
		}},
	}

	outputs := []struct {
		name         string
		stdout, file int
	}{
		{name: "stdout", stdout: 0, file: unlimited},
		{name: "output file", stdout: unlimited, file: 0},
	}

	sources := []struct {
		start func(s *blockedSession) []Executer
		name  string
	}{
		{name: "message", start: func(s *blockedSession) []Executer {
			go s.cli.onMessage(s.ctx, Message{Type: Response, Data: "hello"})

			return nil
		}},
		{name: "command", start: func(*blockedSession) []Executer { return []Executer{printBoth("hello")} }},
		{name: "held message after exit", start: func(s *blockedSession) []Executer {
			s.cli.held = []Message{{Type: Response, Data: "hello"}}

			return []Executer{executerFunc(func(ExecutionContext) (Executer, error) { return nil, ErrExit })}
		}},
	}

	for _, out := range outputs {
		for _, source := range sources {
			for _, interrupt := range interrupts {
				t.Run(out.name+"/"+source.name+"/"+interrupt.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						release := make(chan struct{})
						defer close(release)

						s := newBlockedSession(t, &blockingOutput{release: release, free: out.stdout})
						file := s.limit.Writer(&blockingOutput{release: release, free: out.file})
						cmds := source.start(s)

						time.AfterFunc(time.Hour, func() { interrupt.press(s) })

						begun := time.Now()
						_ = s.cli.Run(s.ctx, RunOptions{Commands: cmds, OutputFile: file, OutputLimit: s.limit})

						assert.Equal(t, time.Hour+output.DrainTime, time.Since(begun))
						assert.True(t, s.limit.Dropped())
						assert.Error(t, s.ctx.Err(), "dropped output must end the session")
					})
				})
			}
		}
	}
}

func TestCLI_Run_CtrlCRestoresCursorWhenFileIsBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)

		screen := &blockingOutput{free: 10}
		s := newBlockedSession(t, screen)
		s.cli.held = []Message{{Type: Response, Data: "hello"}}
		file := s.limit.Writer(&blockingOutput{release: release})

		time.AfterFunc(time.Minute, func() { s.cli.OnKeyEvent(ctrlC) })

		_ = s.cli.Run(s.ctx, RunOptions{
			Commands:    []Executer{printBoth("hello")},
			OutputFile:  file,
			OutputLimit: s.limit,
			Interactive: true,
		})

		assert.Equal(t, HideCursor+WelcomMessage+"\nhello"+ShowCursor, screen.written)
	})
}

func TestCLI_Run_TakenCtrlCLimitsLastWrites(t *testing.T) {
	for _, connectionEnded := range []bool{false, true} {
		t.Run(fmt.Sprintf("connection ended: %t", connectionEnded), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)

				s := newBlockedSession(t, &blockingOutput{release: release})
				s.cli.held = []Message{{Type: Response, Data: "hello"}}

				ctx, end := context.WithCancelCause(s.ctx)
				defer end(nil)

				// Like an editor, it takes Ctrl+C and clears its text after that.
				editor := executerFunc(func(exCtx ExecutionContext) (Executer, error) {
					s.cli.OnKeyEvent(ctrlC)
					assert.Equal(t, ctrlC, <-s.cli.inputStream)
					synctest.Wait()

					if connectionEnded {
						end(ErrConnectionEnded)
					} else {
						_ = exCtx.Print("clear")
					}

					return nil, ErrInterrupted
				})

				begun := time.Now()
				err := s.cli.Run(ctx, RunOptions{Commands: []Executer{editor}, OutputLimit: s.limit})

				require.ErrorIs(t, err, ErrInterrupted)
				assert.Equal(t, output.DrainTime, time.Since(begun))
			})
		})
	}
}

// limitRecorder is an OutputLimit that keeps the names of the calls.
type limitRecorder struct {
	calls []string
	mu    sync.Mutex
}

func (r *limitRecorder) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = append(r.calls, call)
}

func (r *limitRecorder) Start()  { r.record("start") }
func (r *limitRecorder) Stop()   { r.record("stop") }
func (r *limitRecorder) Finish() { r.record("finish") }

func TestCLI_Run_LimitFollowsCtrlC(t *testing.T) {
	enter := KeyEvent{Key: KeyEnter}

	tests := []struct {
		endErr error
		name   string
		keys   []KeyEvent
		// calls are those before the end of the run.
		calls []string
	}{
		{name: "no key", endErr: ErrExit},
		{name: "Ctrl+C ends the run", keys: []KeyEvent{ctrlC}, endErr: ErrInterrupted, calls: []string{"start"}},
		{name: "session goes on", keys: []KeyEvent{ctrlC, enter}, endErr: ErrInterrupted, calls: []string{"start", "stop"}},
		{name: "Ctrl+C again", keys: []KeyEvent{ctrlC, enter, ctrlC}, endErr: ErrInterrupted, calls: []string{"start", "stop", "start"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cli, _, _ := newPingCLI(t)
				limit := &limitRecorder{}

				// The command takes the keys as an editor does.
				take := executerFunc(func(ExecutionContext) (Executer, error) {
					for _, key := range tt.keys {
						cli.OnKeyEvent(key)
						assert.Equal(t, key, <-cli.inputStream)
						synctest.Wait()
					}

					assert.Equal(t, tt.calls, limit.calls)

					return nil, tt.endErr
				})

				err := cli.Run(t.Context(), RunOptions{Commands: []Executer{take}, OutputLimit: limit})

				require.ErrorIs(t, err, tt.endErr)
				assert.Equal(t, append(tt.calls, "finish"), limit.calls)
			})
		})
	}
}

func TestCLI_Run_PendingCtrlCStopsNewMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newBlockedSession(t, io.Discard)

		// Enough senders for a random choice between a message and the key to take a message.
		for range 20 {
			go s.cli.onMessage(s.ctx, Message{Type: Response, Data: "unexpected"})
		}

		press := executerFunc(func(ExecutionContext) (Executer, error) {
			s.cli.OnKeyEvent(ctrlC)
			synctest.Wait()

			return nil, nil
		})

		err := s.cli.Run(s.ctx, RunOptions{Commands: []Executer{press}, OutputLimit: s.limit})

		require.ErrorIs(t, err, ErrExit)
		assert.False(t, s.limit.Dropped())
	})
}

func TestCLI_Run_CtrlCAfterConnectionEndedIsExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)

		s := newBlockedSession(t, &blockingOutput{release: release})

		ctx, end := context.WithCancelCause(s.ctx)
		end(ErrConnectionEnded)

		s.cli.held = []Message{{Type: Response, Data: "hello"}}

		time.AfterFunc(time.Hour, func() { s.cli.OnKeyEvent(ctrlC) })

		err := s.cli.Run(ctx, RunOptions{OutputLimit: s.limit})

		assert.ErrorIs(t, err, ErrExit)
	})
}

func TestCLI_Run_KeyAfterConnectionEndedIsNotTaken(t *testing.T) {
	// Without a fixed order, the key would be taken in about half of the runs.
	for range 20 {
		s := newBlockedSession(t, io.Discard)

		ctx, end := context.WithCancelCause(s.ctx)

		last := executerFunc(func(ExecutionContext) (Executer, error) {
			end(ErrConnectionEnded)
			s.cli.OnKeyEvent(KeyEvent{Key: KeyEsc})
			time.Sleep(time.Millisecond)

			return nil, nil
		})

		assert.NoError(t, s.cli.Run(ctx, RunOptions{Commands: []Executer{last}, OutputLimit: s.limit}))
	}
}
