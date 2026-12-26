package core

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// testLimit is how long a test waits for something that should happen at once.
const testLimit = 5 * time.Second

var ctrlC = KeyEvent{Key: KeyCtrlC}

// takeKey returns the next key the client delivers to the run loop or an editor.
func takeKey(t *testing.T, cli *CLI) KeyEvent {
	t.Helper()

	select {
	case event := <-cli.inputStream:
		return event
	case <-time.After(testLimit):
		require.FailNow(t, "no key was delivered")

		return KeyEvent{}
	}
}

// untilDone blocks like an operation that only ends with its context.
func untilDone(ctx context.Context) error {
	<-ctx.Done()

	return ctx.Err()
}

func TestCLI_OnKeyEvent_KeepsKeysInOrder(t *testing.T) {
	cli, _, _ := newPingCLI(t)

	want := make([]KeyEvent, 0, 100)
	for r := range rune(100) {
		want = append(want, KeyEvent{Rune: r})
	}

	// Nobody takes the keys yet: a key that blocks fails the test with a timeout.
	for _, event := range want {
		cli.OnKeyEvent(event)
	}

	got := make([]KeyEvent, 0, len(want))
	for range want {
		got = append(got, takeKey(t, cli))
	}

	assert.Equal(t, want, got)

	cli.OnKeyEvent(ctrlC)
	assert.Equal(t, ctrlC, takeKey(t, cli), "a key pressed after the queue was empty")
}

func TestExecutionContext_CtrlCInterrupts(t *testing.T) {
	tests := []struct {
		expect func(wsConn *MockConnectionHandler)
		run    func(exCtx ExecutionContext) error
		name   string
	}{
		{
			name: "send",
			expect: func(wsConn *MockConnectionHandler) {
				wsConn.EXPECT().Send(mock.Anything, "hello").RunAndReturn(func(ctx context.Context, _ string) error {
					return untilDone(ctx)
				})
			},
			run: func(exCtx ExecutionContext) error { return exCtx.SendRequest("hello") },
		},
		{
			name: "sendbin",
			expect: func(wsConn *MockConnectionHandler) {
				wsConn.EXPECT().SendBinary(mock.Anything, []byte("hello")).
					RunAndReturn(func(ctx context.Context, _ []byte) error { return untilDone(ctx) })
			},
			run: func(exCtx ExecutionContext) error { return exCtx.SendBinaryRequest([]byte("hello")) },
		},
		{
			name: "ping",
			expect: func(wsConn *MockConnectionHandler) {
				wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(untilDone)
			},
			run: func(exCtx ExecutionContext) error { return exCtx.Ping() },
		},
		{
			name: "wait without a limit",
			run: func(exCtx ExecutionContext) error {
				_, err := exCtx.WaitForResponse(0)

				return err
			},
		},
		{
			name: "wait with a limit",
			run: func(exCtx ExecutionContext) error {
				_, err := exCtx.WaitForResponse(time.Minute)

				return err
			},
		},
		{
			name: "sleep",
			run:  func(exCtx ExecutionContext) error { return exCtx.Sleep(time.Minute) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+" while it runs", func(t *testing.T) {
			cli, wsConn, _ := newPingCLI(t)
			if tt.expect != nil {
				tt.expect(wsConn)
			}

			result := make(chan error, 1)

			go func() {
				result <- tt.run(newExecutionContext(t.Context(), cli, nil))
			}()

			for _, key := range []Key{KeyEsc, KeyCtrlD, KeyEnter} {
				cli.OnKeyEvent(KeyEvent{Key: key})
			}

			select {
			case err := <-result:
				require.FailNow(t, "another key interrupted the operation", "%v", err)
			case <-time.After(20 * time.Millisecond):
			}

			cli.OnKeyEvent(ctrlC)

			select {
			case err := <-result:
				assert.ErrorIs(t, err, ErrExit)
			case <-time.After(testLimit):
				require.FailNow(t, "Ctrl+C did not interrupt the operation")
			}
		})

		t.Run(tt.name+" before it starts", func(t *testing.T) {
			// The connection expects no call.
			cli, _, _ := newPingCLI(t)

			cli.OnKeyEvent(KeyEvent{Rune: 'a'})
			cli.OnKeyEvent(ctrlC)

			assert.ErrorIs(t, tt.run(newExecutionContext(t.Context(), cli, nil)), ErrExit)
		})
	}
}

func TestExecutionContext_CtrlCKeepsResultOfFinishedOperation(t *testing.T) {
	cli, wsConn, _ := newPingCLI(t)
	exCtx := newExecutionContext(t.Context(), cli, nil)

	wsConn.EXPECT().Send(mock.Anything, "hello").RunAndReturn(func(context.Context, string) error {
		cli.OnKeyEvent(ctrlC)

		return nil
	}).Once()

	require.NoError(t, exCtx.SendRequest("hello"))
	assert.ErrorIs(t, exCtx.SendRequest("after"), ErrExit)
}

func TestExecutionContext_TakenCtrlCDoesNotInterrupt(t *testing.T) {
	cli, _, _ := newPingCLI(t)

	// The fuzzy search takes Ctrl+C and the editor the key after it, which starts the command.
	cli.OnKeyEvent(ctrlC)
	cli.OnKeyEvent(KeyEvent{Key: KeyEnter})
	assert.Equal(t, ctrlC, takeKey(t, cli))
	assert.Equal(t, KeyEvent{Key: KeyEnter}, takeKey(t, cli))

	assert.NoError(t, newExecutionContext(t.Context(), cli, nil).Sleep(time.Millisecond))
}

func TestExecutionContext_CancelledSessionIsNotCtrlC(t *testing.T) {
	cli, _, _ := newPingCLI(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := newExecutionContext(ctx, cli, nil).WaitForResponse(0)

	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrExit)
}

func TestCLI_Run_CtrlCSkipsFollowingCommands(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(NewMockCommandFactory(t), wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

	sleep := executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		cli.OnKeyEvent(ctrlC)

		return nil, exCtx.Sleep(time.Minute)
	})
	after := executerFunc(func(ExecutionContext) (Executer, error) {
		t.Error("the command after the interrupted one ran")

		return nil, nil
	})

	err := cli.Run(t.Context(), RunOptions{Commands: []Executer{sleep, after}})

	require.ErrorIs(t, err, ErrExit)
	assert.NotErrorIs(t, err, ErrCommandsUnfinished)
}

func TestCLI_Run_CtrlCThatClosesConnectionIsExit(t *testing.T) {
	send := executerFunc(func(exCtx ExecutionContext) (Executer, error) { return nil, exCtx.SendRequest("hello") })
	wait := executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		_, err := exCtx.WaitForResponse(0)

		return nil, err
	})

	exit := executerFunc(func(ExecutionContext) (Executer, error) { return nil, ErrExit })

	tests := []struct {
		name     string
		commands []Executer
		// mayExit tells that the run loop may take the pending Ctrl+C before it sees the cancelled context.
		// Both are ready then, and select picks one at random.
		mayExit bool
	}{
		{name: "after the last command", commands: []Executer{send}, mayExit: true},
		{name: "before another command", commands: []Executer{send, wait}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli, wsConn, _ := newPingCLI(t)

			if tt.mayExit {
				factory := NewMockCommandFactory(t)
				factory.EXPECT().Create("exit").Return(exit, nil).Maybe()

				cli.cmdFactory = factory
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			// The send completes, but Ctrl+C still closes the connection, which cancels the session.
			wsConn.EXPECT().Send(mock.Anything, "hello").RunAndReturn(func(context.Context, string) error {
				cli.OnKeyEvent(ctrlC)
				cancel()

				return nil
			})

			assert.ErrorIs(t, cli.Run(ctx, RunOptions{Commands: tt.commands}), ErrExit)
		})
	}
}

func TestExecutionContext_EditorContext(t *testing.T) {
	connectionEnded := fmt.Errorf("lost: %w", ErrConnectionEnded)

	// cancelled waits until ctx is cancelled and returns the cause.
	cancelled := func(t *testing.T, ctx context.Context) error {
		t.Helper()

		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(testLimit):
			require.FailNow(t, "the context was not cancelled")

			return nil
		}
	}

	tests := []struct {
		cause     error
		wantCause error
		name      string
		// wantKeys tells that the pressed keys must be taken before the context is cancelled.
		wantKeys bool
	}{
		{name: "connection ended", cause: connectionEnded, wantCause: connectionEnded, wantKeys: true},
		{name: "signal", wantCause: context.Canceled},
		{name: "keyboard failure", cause: assert.AnError, wantCause: assert.AnError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli, _, _ := newPingCLI(t)
			defer close(cli.done)

			session, end := context.WithCancelCause(context.Background())
			ctx, cancel := newExecutionContext(session, cli, nil).editorContext()

			defer cancel()

			cli.OnKeyEvent(KeyEvent{Rune: 'a'})
			cli.OnKeyEvent(ctrlC)
			end(tt.cause)

			if tt.wantKeys {
				assert.Equal(t, KeyEvent{Rune: 'a'}, takeKey(t, cli))
				assert.NoError(t, ctx.Err(), "Ctrl+C is not taken yet")
				assert.Equal(t, ctrlC, takeKey(t, cli))
			}

			assert.Equal(t, tt.wantCause, cancelled(t, ctx))
		})
	}

	t.Run("editor closed before the keys are taken", func(t *testing.T) {
		cli, _, _ := newPingCLI(t)
		defer close(cli.done)

		session, end := context.WithCancelCause(context.Background())
		ctx, cancel := newExecutionContext(session, cli, nil).editorContext()

		cli.OnKeyEvent(ctrlC)
		end(connectionEnded)
		cancel()

		assert.Equal(t, context.Canceled, cancelled(t, ctx))
	})
}

func TestExecutionContext_PendingCtrlCKeepsEditorClosed(t *testing.T) {
	session, end := context.WithCancelCause(context.Background())
	end(ErrConnectionEnded)

	// The mock fails the test if an editor is opened.
	cli := &CLI{editor: NewMockEditor(t)}
	cli.keys.push(ctrlC)

	exCtx := newExecutionContext(session, cli, nil)

	_, err := exCtx.EditorMode("")
	assert.ErrorIs(t, err, ErrExit)

	_, err = exCtx.BinaryMode("")
	assert.ErrorIs(t, err, ErrExit)
}
