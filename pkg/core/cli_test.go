package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ksysoev/wsget/pkg/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func newCLIWithBufferOutput(t *testing.T) (*CLI, *bytes.Buffer) {
	t.Helper()

	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := &bytes.Buffer{}

	return NewCLI(factory, wsConn, output, editor, NewMockFormater(t)), output
}

func TestNewCLI(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().Send(context.Background(), mock.Anything).Return(nil)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	if cli.formater == nil {
		t.Error("Expected non-nil formater")
	}

	if cli.wsConn != wsConn {
		t.Error("Expected wsConn to be set")
	}

	if cli.editor == nil {
		t.Error("Expected non-nil editor")
	}

	if err := wsConn.Send(context.Background(), "Hello, world!"); err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan bool)

	go func() {
		err := cli.Run(ctx, RunOptions{})
		if err != nil {
			t.Errorf("Unexpected error: %v", err)
		}

		done <- true
	}()

	select {
	case <-done:
	case <-time.After(time.Millisecond * 10):
		t.Error("Expected cli to stop")
	}
}

func TestNewCLIRunWithCommands(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	cmd := NewMockExecuter(t)
	cmd.EXPECT().Execute(mock.Anything).Return(nil, ErrInterrupted)

	err := cli.Run(context.Background(), RunOptions{Commands: []Executer{cmd}})
	if err == nil {
		t.Fatalf("Expected error, but got nothing")
	}

	if !errors.Is(err, ErrInterrupted) {
		t.Errorf("Exit.Execute() error = %v, wantErr interupted", err)
	}
}

func TestCLI_OnKeyEvent(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	// Test that OnKeyEvent sends event to inputStream
	event := KeyEvent{Key: KeyEnter, Rune: '\n'}

	// Send event in a goroutine to avoid blocking
	go cli.OnKeyEvent(event)

	// Receive the event from the inputStream with timeout
	select {
	case receivedEvent := <-cli.inputStream:
		if receivedEvent != event {
			t.Errorf("Expected event %v, got %v", event, receivedEvent)
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for event")
	}
}

func TestCLI_OnMessage(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	// Test that onMessage is called and sends message to messages channel
	ctx := context.Background()
	testMsg := []byte("test message")
	isBinary := false

	// Send message in a goroutine
	go onMessageFunc(ctx, testMsg, isBinary)

	// Receive the message from the messages channel with timeout
	select {
	case receivedMsg := <-cli.messages:
		if receivedMsg.Data != string(testMsg) {
			t.Errorf("Expected message data %s, got %s", string(testMsg), receivedMsg.Data)
		}

		if receivedMsg.Type != Response {
			t.Errorf("Expected message type Response, got %v", receivedMsg.Type)
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for message")
	}
}

func TestCLI_OnMessage_ContextCancelled(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	_ = NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	// Test that onMessage doesn't block when context is cancelled
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	testMsg := []byte("test message")
	testIsBinary := false

	// This should not block
	done := make(chan bool)

	go func() {
		onMessageFunc(ctx, testMsg, testIsBinary)

		done <- true
	}()

	select {
	case <-done:
		// Success - function returned without blocking
	case <-time.After(100 * time.Millisecond):
		t.Error("onMessage blocked when context was cancelled")
	}
}

func TestMessageType_String(t *testing.T) {
	tests := []struct {
		name     string
		expected string
		msgType  MessageType
	}{
		{
			name:     "Request type",
			msgType:  Request,
			expected: "Request",
		},
		{
			name:     "Response type",
			msgType:  Response,
			expected: "Response",
		},
		{
			name:     "Undefined type",
			msgType:  MessageType(99),
			expected: "Not defined",
		},
		{
			name:     "RequestBinary type",
			msgType:  RequestBinary,
			expected: "RequestBinary",
		},
		{
			name:     "ResponseBinary type",
			msgType:  ResponseBinary,
			expected: "ResponseBinary",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.msgType.String()
			if result != tt.expected {
				t.Errorf("MessageType.String() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestCLI_Run_KeyboardEvents(t *testing.T) {
	tests := []struct {
		name         string
		expectedCmd  string
		keyEvent     KeyEvent
		shouldCreate bool
	}{
		{
			name:         "Enter key triggers edit command",
			keyEvent:     KeyEvent{Key: KeyEnter},
			expectedCmd:  "edit",
			shouldCreate: true,
		},
		{
			name:         "Ctrl+C triggers exit command",
			keyEvent:     KeyEvent{Key: KeyCtrlC},
			expectedCmd:  "exit",
			shouldCreate: true,
		},
		{
			name:         "Ctrl+D triggers exit command",
			keyEvent:     KeyEvent{Key: KeyCtrlD},
			expectedCmd:  "exit",
			shouldCreate: true,
		},
		{
			name:         "Esc triggers exit command",
			keyEvent:     KeyEvent{Key: KeyEsc},
			expectedCmd:  "exit",
			shouldCreate: true,
		},
		{
			name:         "Line feed is ignored",
			keyEvent:     KeyEvent{Key: KeyCtrlJ},
			expectedCmd:  "",
			shouldCreate: false,
		},
		{
			name:         "Alt with a character is ignored",
			keyEvent:     KeyEvent{Key: KeyEsc, Rune: 'b'},
			expectedCmd:  "",
			shouldCreate: false,
		},
		{
			name:         "Colon triggers editcmd command",
			keyEvent:     KeyEvent{Rune: ':'},
			expectedCmd:  "editcmd",
			shouldCreate: true,
		},
		{
			name:         "Ctrl+L clears screen",
			keyEvent:     KeyEvent{Key: KeyCtrlL},
			expectedCmd:  "",
			shouldCreate: false,
		},
		{
			name:         "Ctrl+B triggers editbin command",
			keyEvent:     KeyEvent{Key: KeyCtrlB},
			expectedCmd:  "editbin",
			shouldCreate: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wsConn := NewMockConnectionHandler(t)
			wsConn.EXPECT().SetOnMessage(mock.Anything)

			factory := NewMockCommandFactory(t)

			if tt.shouldCreate {
				mockCmd := NewMockExecuter(t)
				mockCmd.EXPECT().Execute(mock.Anything).Return(nil, ErrInterrupted)
				factory.EXPECT().Create(tt.expectedCmd).Return(mockCmd, nil)
			}

			editor := NewMockEditor(t)
			editor.EXPECT().SetInput(mock.Anything)

			output := os.Stdout
			cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			// Start CLI.Run in a goroutine
			errChan := make(chan error)

			go func() {
				errChan <- cli.Run(ctx, RunOptions{})
			}()

			// Wait a bit for the Run to start
			time.Sleep(10 * time.Millisecond)

			// Send the key event
			cli.OnKeyEvent(tt.keyEvent)

			// Wait for error or timeout
			select {
			case err := <-errChan:
				if tt.shouldCreate && !errors.Is(err, ErrInterrupted) {
					t.Errorf("Expected ErrInterrupted, got %v", err)
				}
			case <-time.After(100 * time.Millisecond):
				if tt.shouldCreate {
					t.Error("Test timed out waiting for command execution")
				}

				cancel()
			}
		})
	}
}

func TestCLI_ChannelsClosedAfterRun(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, os.Stdout, editor, NewMockFormater(t))

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)

	go func() {
		errCh <- cli.Run(ctx, RunOptions{})
	}()

	time.Sleep(10 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("unexpected error from Run: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Run did not exit after context cancellation")
	}

	// done channel should be closed after Run exits.
	_, ok := <-cli.done
	if ok {
		t.Error("done should be closed after Run exits")
	}

	select {
	case _, ok = <-cli.messages:
		if !ok {
			t.Error("messages should remain open after Run exits")
		}
	default:
	}
}

func TestCLI_OnKeyEvent_NonBlockingAfterRunExits(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, os.Stdout, editor, NewMockFormater(t))

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)

	go func() {
		errCh <- cli.Run(ctx, RunOptions{})
	}()

	time.Sleep(10 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		assert.NoError(t, err)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Run did not exit after context cancellation")
	}

	// OnKeyEvent must not block after Run has exited.
	done := make(chan struct{})

	go func() {
		cli.OnKeyEvent(KeyEvent{Key: KeyEnter})
		close(done)
	}()

	select {
	case <-done:
		// success — OnKeyEvent returned without blocking
	case <-time.After(100 * time.Millisecond):
		t.Error("OnKeyEvent blocked after Run exited")
	}
}

func TestCLI_OnMessage_NonBlockingAfterRunExits(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, os.Stdout, editor, NewMockFormater(t))

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)

	go func() {
		errCh <- cli.Run(ctx, RunOptions{})
	}()

	cancel()

	select {
	case err := <-errCh:
		assert.NoError(t, err)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Run did not exit after context cancellation")
	}

	done := make(chan struct{})

	go func() {
		onMessageFunc(context.Background(), []byte("response"), false)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Error("onMessage blocked after Run exited")
	}
}

func TestCLI_Run_MessagesChannel(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	factory := NewMockCommandFactory(t)

	mockCmd := NewMockExecuter(t)
	mockCmd.EXPECT().Execute(mock.Anything).Return(nil, ErrInterrupted)
	factory.EXPECT().Create(mock.MatchedBy(func(s string) bool {
		return strings.HasPrefix(s, "print Response")
	})).Return(mockCmd, nil)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start CLI.Run in a goroutine
	errChan := make(chan error)

	go func() {
		errChan <- cli.Run(ctx, RunOptions{})
	}()

	// Wait for Run to start
	time.Sleep(10 * time.Millisecond)

	// Send a message through the WebSocket handler
	go onMessageFunc(ctx, []byte("test message"), false)

	// Wait for error or timeout
	select {
	case err := <-errChan:
		if !errors.Is(err, ErrInterrupted) {
			t.Errorf("Expected ErrInterrupted, got %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Test timed out waiting for message processing")
		cancel()
	}
}

func TestCLI_OnMessage_Binary(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	output := os.Stdout
	cli := NewCLI(factory, wsConn, output, editor, NewMockFormater(t))

	ctx := context.Background()
	testMsg := []byte{0x01, 0x02, 0x03}
	expectedData := base64.StdEncoding.EncodeToString(testMsg)

	go onMessageFunc(ctx, testMsg, true)

	select {
	case receivedMsg := <-cli.messages:
		assert.Equal(t, expectedData, receivedMsg.Data, "binary message data should be base64-encoded")
		assert.Equal(t, ResponseBinary, receivedMsg.Type, "binary message type should be ResponseBinary")
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for binary message")
	}
}

func TestCLI_Run_InteractiveOutputEnabled(t *testing.T) {
	cli, output := newCLIWithBufferOutput(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := cli.Run(ctx, RunOptions{Interactive: true})
	assert.NoError(t, err)

	printed := output.String()
	assert.Contains(t, printed, HideCursor)
	assert.Contains(t, printed, ShowCursor)
	assert.Contains(t, printed, WelcomMessage)
}

func TestCLI_Run_InteractiveOutputDisabled(t *testing.T) {
	cli, output := newCLIWithBufferOutput(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := cli.Run(ctx, RunOptions{Interactive: false})
	assert.NoError(t, err)

	printed := output.String()
	assert.NotContains(t, printed, HideCursor)
	assert.NotContains(t, printed, ShowCursor)
	assert.NotContains(t, printed, WelcomMessage)
}

// executerFunc adapts a function to the Executer interface.
type executerFunc func(ExecutionContext) (Executer, error)

func (f executerFunc) Execute(exCtx ExecutionContext) (Executer, error) {
	return f(exCtx)
}

func TestCLI_Run_PendingCommandsConsumeMessageBeforeLoop(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	// No expectations: the run loop must not turn the message into a print command
	// while commands are still pending.
	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The reply is already on its way before any pending command has run.
	go onMessageFunc(ctx, []byte("reply"), false)

	const noops = 20

	executed := 0
	cmds := make([]Executer, 0, noops+1)

	for range noops {
		cmds = append(cmds, executerFunc(func(ExecutionContext) (Executer, error) {
			executed++

			// Give the message sender time to block on the messages channel, so the
			// reply is deliverable while commands are still pending.
			time.Sleep(time.Millisecond)

			return nil, nil
		}))
	}

	var received Message

	cmds = append(cmds, executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		msg, err := exCtx.WaitForResponse(time.Second)
		if err != nil {
			return nil, err
		}

		received = msg

		return nil, ErrInterrupted
	}))

	err := cli.Run(ctx, RunOptions{Commands: cmds})

	assert.ErrorIs(t, err, ErrInterrupted)
	assert.Equal(t, noops, executed)
	assert.Equal(t, Message{Type: Response, Data: "reply"}, received)
}

func TestCLI_Run_ExecutesFollowUpCommands(t *testing.T) {
	cli, _ := newCLIWithBufferOutput(t)

	var order []string

	last := executerFunc(func(ExecutionContext) (Executer, error) {
		order = append(order, "follow-up")

		return nil, ErrInterrupted
	})

	first := executerFunc(func(ExecutionContext) (Executer, error) {
		order = append(order, "first")

		return last, nil
	})

	err := cli.Run(context.Background(), RunOptions{Commands: []Executer{first}})

	assert.ErrorIs(t, err, ErrInterrupted)
	assert.Equal(t, []string{"first", "follow-up"}, order)
}

func TestCLI_Run_CancelledContextSkipsPendingCommands(t *testing.T) {
	cli, _ := newCLIWithBufferOutput(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// No expectations: the command must not be executed.
	cmd := NewMockExecuter(t)

	err := cli.Run(ctx, RunOptions{Commands: []Executer{cmd}})

	assert.ErrorIs(t, err, ErrCommandsUnfinished)
	assert.ErrorIs(t, err, context.Canceled)
	assert.EqualError(t, err, context.Canceled.Error())
}

func TestCLI_Run_CancelledAfterPendingCommandsFinished(t *testing.T) {
	cli, _ := newCLIWithBufferOutput(t)

	ctx, cancel := context.WithCancel(context.Background())

	// The only queued command finishes and cancels the context: nothing is left unfinished.
	cmd := executerFunc(func(ExecutionContext) (Executer, error) {
		cancel()

		return nil, nil
	})

	err := cli.Run(ctx, RunOptions{Commands: []Executer{cmd}})

	assert.NoError(t, err)
}

func TestCLI_Run_PendingExitIsNotUnfinished(t *testing.T) {
	cli, _ := newCLIWithBufferOutput(t)

	exit := executerFunc(func(ExecutionContext) (Executer, error) {
		return nil, ErrExit
	})

	// No expectations: the exit ends the run before the next command.
	next := NewMockExecuter(t)

	err := cli.Run(context.Background(), RunOptions{Commands: []Executer{exit, next}})

	assert.ErrorIs(t, err, ErrExit)
	assert.ErrorIs(t, err, ErrInterrupted)
	assert.NotErrorIs(t, err, ErrCommandsUnfinished)
}

func TestCLI_Run_CommandErrorWrap(t *testing.T) {
	errBoom := errors.New("boom")

	failing := executerFunc(func(ExecutionContext) (Executer, error) {
		return nil, errBoom
	})

	tests := []struct {
		trigger        func(cli *CLI, onMessage func(context.Context, []byte, bool))
		name           string
		raw            string
		pending        []Executer
		wantUnfinished bool
	}{
		{
			name:           "pending command",
			pending:        []Executer{failing},
			wantUnfinished: true,
		},
		{
			name: "command from key event",
			raw:  "exit",
			trigger: func(cli *CLI, _ func(context.Context, []byte, bool)) {
				cli.OnKeyEvent(KeyEvent{Key: KeyCtrlC})
			},
		},
		{
			name: "command from message",
			raw:  "print Response hello",
			trigger: func(_ *CLI, onMessage func(context.Context, []byte, bool)) {
				onMessage(context.Background(), []byte("hello"), false)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wsConn := NewMockConnectionHandler(t)

			var onMessageFunc func(context.Context, []byte, bool)

			wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
				onMessageFunc = f
			})

			factory := NewMockCommandFactory(t)
			if tt.raw != "" {
				factory.EXPECT().Create(tt.raw).Return(failing, nil)
			}

			editor := NewMockEditor(t)
			editor.EXPECT().SetInput(mock.Anything)

			cli := NewCLI(factory, wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			if tt.trigger != nil {
				go tt.trigger(cli, onMessageFunc)
			}

			err := cli.Run(ctx, RunOptions{Commands: tt.pending})

			assert.ErrorIs(t, err, errBoom)
			assert.EqualError(t, err, "failed to execute command: boom")
			assert.Equal(t, tt.wantUnfinished, errors.Is(err, ErrCommandsUnfinished))
		})
	}
}

func TestCLI_Run_PrintsMessagesHeldDuringPingAfterIt(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	// Both messages reach the read loop before the pong does.
	wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(func(ctx context.Context) error {
		onMessageFunc(ctx, []byte("first"), false)
		onMessageFunc(ctx, []byte("second"), false)

		return ctx.Err()
	})

	var order []string

	printCmd := func(name string, err error) Executer {
		return executerFunc(func(ExecutionContext) (Executer, error) {
			order = append(order, name)

			return nil, err
		})
	}

	factory := NewMockCommandFactory(t)
	factory.EXPECT().Create("print Response first").Return(printCmd("first", nil), nil).Once()
	factory.EXPECT().Create("print Response second").Return(printCmd("second", nil), nil).Once()
	factory.EXPECT().Create("print Response third").Return(printCmd("third", ErrInterrupted), nil).Once()

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ping := executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		if err := exCtx.Ping(); err != nil {
			return nil, err
		}

		order = append(order, "pong")

		// A message that arrives after the pong is printed after the held ones.
		go onMessageFunc(ctx, []byte("third"), false)

		return nil, nil
	})

	err := cli.Run(ctx, RunOptions{Commands: []Executer{ping}})

	assert.ErrorIs(t, err, ErrInterrupted)
	assert.Equal(t, []string{"pong", "first", "second", "third"}, order)
}

func TestCLI_Run_PrintsHeldMessagesWhenPingTimesOut(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)

	var onMessageFunc func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessageFunc = f
	})

	// The server keeps sending data but never answers the ping.
	wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(func(ctx context.Context) error {
		onMessageFunc(ctx, []byte("first"), false)
		onMessageFunc(ctx, []byte("second"), false)
		<-ctx.Done()

		return ctx.Err()
	})

	var printed []string

	printCmd := func(name string) Executer {
		return executerFunc(func(ExecutionContext) (Executer, error) {
			printed = append(printed, name)

			return nil, nil
		})
	}

	factory := NewMockCommandFactory(t)
	factory.EXPECT().Create("print Response first").Return(printCmd("first"), nil).Once()
	factory.EXPECT().Create("print Response second").Return(printCmd("second"), nil).Once()

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))
	cli.pingTimeout = 50 * time.Millisecond

	ping := executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		return nil, exCtx.Ping()
	})

	err := cli.Run(t.Context(), RunOptions{Commands: []Executer{ping}})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ErrorContains(t, err, "no pong received within 50ms")
	assert.Equal(t, []string{"first", "second"}, printed)
}

func TestCLI_Run_PrintsHeldMessagesHoweverSessionEnds(t *testing.T) {
	errClosed := errors.New("connection closed")

	pressCtrlC := func(cli *CLI, _ context.CancelFunc) { cli.OnKeyEvent(KeyEvent{Key: KeyCtrlC}) }
	cancelSession := func(_ *CLI, cancel context.CancelFunc) { cancel() }

	exit := executerFunc(func(ExecutionContext) (Executer, error) { return nil, ErrExit })
	sleep := executerFunc(func(exCtx ExecutionContext) (Executer, error) { return nil, exCtx.Sleep(time.Minute) })

	tests := []struct {
		// duringPing ends the session while the ping waits for its pong. If it is nil, the pong arrives.
		duringPing func(cli *CLI, cancel context.CancelFunc)
		// afterPing ends the session while the commands in next run.
		afterPing func(cli *CLI, cancel context.CancelFunc)
		pingErr   error
		wantErr   error
		name      string
		next      []Executer
		// waits is the number of held messages that the commands after the ping take.
		waits int
	}{
		{name: "cancelled during the ping", duringPing: cancelSession, wantErr: context.Canceled},
		{name: "Ctrl+C during the ping", duringPing: pressCtrlC, wantErr: ErrExit},
		{
			name: "Ctrl+C that also closes the connection",
			duringPing: func(cli *CLI, cancel context.CancelFunc) {
				pressCtrlC(cli, cancel)
				cancel()
			},
			wantErr: ErrExit,
		},
		{name: "connection closed during the ping", pingErr: errClosed, wantErr: errClosed},
		{
			name:       "connection closed and session cancelled during the ping",
			duringPing: cancelSession,
			pingErr:    errClosed,
			wantErr:    context.Canceled,
		},
		{name: "cancelled during a later sleep", afterPing: cancelSession, next: []Executer{sleep}, wantErr: context.Canceled},
		{name: "Ctrl+C during a later sleep", afterPing: pressCtrlC, next: []Executer{sleep}, wantErr: ErrExit},
		{name: "exit after the ping", next: []Executer{exit}, wantErr: ErrExit},
		{name: "exit after a wait took a message", waits: 1, next: []Executer{exit}, wantErr: ErrExit},
		{name: "exit after waits took all messages", waits: 3, next: []Executer{exit}, wantErr: ErrExit},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			held := []string{"first", "second", "third"}

			wsConn := NewMockConnectionHandler(t)

			var onMessageFunc func(context.Context, []byte, bool)

			wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
				onMessageFunc = f
			})

			var printed, taken []string

			factory := NewMockCommandFactory(t)
			for _, msg := range held[tt.waits:] {
				factory.EXPECT().Create("print Response "+msg).Return(executerFunc(func(ExecutionContext) (Executer, error) {
					printed = append(printed, msg)

					return nil, nil
				}), nil).Once()
			}

			editor := NewMockEditor(t)
			editor.EXPECT().SetInput(mock.Anything)

			cli := NewCLI(factory, wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(func(pingCtx context.Context) error {
				for _, msg := range held {
					onMessageFunc(pingCtx, []byte(msg), false)
				}

				if tt.duringPing != nil {
					tt.duringPing(cli, cancel)
					<-pingCtx.Done()
				}

				return tt.pingErr
			})

			cmds := []Executer{executerFunc(func(exCtx ExecutionContext) (Executer, error) {
				return nil, exCtx.Ping()
			})}

			for range tt.waits {
				cmds = append(cmds, executerFunc(func(exCtx ExecutionContext) (Executer, error) {
					msg, err := exCtx.WaitForResponse(time.Second)
					taken = append(taken, msg.Data)

					return nil, err
				}))
			}

			if tt.afterPing != nil {
				// Delayed, so that the command in next is already running when the session ends.
				cmds = append(cmds, executerFunc(func(ExecutionContext) (Executer, error) {
					timer := time.AfterFunc(20*time.Millisecond, func() { tt.afterPing(cli, cancel) })

					t.Cleanup(func() { timer.Stop() })

					return nil, nil
				}))
			}

			err := cli.Run(ctx, RunOptions{Commands: append(cmds, tt.next...)})

			require.ErrorIs(t, err, tt.wantErr)
			assert.NotErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, held[tt.waits:], append([]string{}, printed...))
			assert.Equal(t, held[:tt.waits], append([]string{}, taken...))
		})
	}
}

func TestCLI_Run_HeldMessageFailsToPrint(t *testing.T) {
	errDiskFull := errors.New("disk full")
	errBoom := errors.New("boom")

	tests := []struct {
		endErr  error
		wantErr error
		name    string
	}{
		{name: "exit command", endErr: ErrExit, wantErr: errDiskFull},
		{name: "Ctrl+C", endErr: errCtrlC, wantErr: errCtrlC},
		{name: "Ctrl+C in an editor", endErr: ErrInterrupted, wantErr: ErrInterrupted},
		{name: "cancelled session", endErr: context.Canceled, wantErr: context.Canceled},
		{name: "failed command", endErr: errBoom, wantErr: errBoom},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli, _ := newCLIWithBufferOutput(t)
			cli.held = []Message{{Type: Response, Data: "held"}}

			factory := NewMockCommandFactory(t)
			factory.EXPECT().Create("print Response held").Return(executerFunc(func(ExecutionContext) (Executer, error) {
				return nil, errDiskFull
			}), nil).Once()

			cli.cmdFactory = factory

			end := executerFunc(func(ExecutionContext) (Executer, error) { return nil, tt.endErr })

			err := cli.Run(t.Context(), RunOptions{Commands: []Executer{end}})

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantErr == errDiskFull, errors.Is(err, errDiskFull))
		})
	}
}

func TestCLI_Run_CancelledDuringSleep(t *testing.T) {
	wsConn := NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// No expectations: nothing is printed once the run is interrupted.
	factory := NewMockCommandFactory(t)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(factory, wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

	sleep := executerFunc(func(exCtx ExecutionContext) (Executer, error) {
		// Cancelled only once the command runs, so the sleep itself is interrupted.
		timer := time.AfterFunc(20*time.Millisecond, cancel)
		defer timer.Stop()

		return nil, exCtx.Sleep(time.Minute)
	})

	start := time.Now()
	err := cli.Run(ctx, RunOptions{Commands: []Executer{sleep}})
	elapsed := time.Since(start)

	// The caller treats an error that wraps context.Canceled as a clean exit.
	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, elapsed, 5*time.Second)
}

// TestCLI_Run_PingWithPendingMessages_RealConnection runs a ping over a real
// connection whose read loop is busy delivering messages the server sent first.
func TestCLI_Run_PingWithPendingMessages_RealConnection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() { _ = c.CloseNow() }()

		for _, msg := range []string{"first", "second"} {
			if err := c.Write(r.Context(), websocket.MessageText, []byte(msg)); err != nil {
				return
			}
		}

		// Reading is what answers the client's ping.
		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	conn, err := ws.New("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	// No expectations: the waits take both messages, so the loop prints none.
	cli := NewCLI(NewMockCommandFactory(t), conn, &bytes.Buffer{}, editor, NewMockFormater(t))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	connDone := make(chan struct{})

	go func() {
		defer close(connDone)

		// How the connection ends after the test is done does not matter here.
		_ = conn.Connect(ctx)
	}()

	select {
	case <-conn.Ready():
	case <-ctx.Done():
		require.FailNow(t, "connection was not established")
	}

	var order []string

	cmds := []Executer{
		executerFunc(func(exCtx ExecutionContext) (Executer, error) {
			// Let the read loop block on delivering the first message.
			time.Sleep(100 * time.Millisecond)

			if err := exCtx.Ping(); err != nil {
				return nil, err
			}

			order = append(order, "pong")

			return nil, nil
		}),
		executerFunc(func(exCtx ExecutionContext) (Executer, error) {
			for range 2 {
				msg, err := exCtx.WaitForResponse(time.Second)
				if err != nil {
					return nil, err
				}

				order = append(order, msg.Data)
			}

			return nil, ErrInterrupted
		}),
	}

	err = cli.Run(ctx, RunOptions{Commands: cmds})

	require.ErrorIs(t, err, ErrInterrupted)
	assert.Equal(t, []string{"pong", "first", "second"}, order)

	cancel()

	select {
	case <-connDone:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "connection did not stop")
	}
}

func TestParseMessageType(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantErr  string
		expected MessageType
	}{
		{name: "Request type", input: "Request", expected: Request},
		{name: "Response type", input: "Response", expected: Response},
		{name: "RequestBinary type", input: "RequestBinary", expected: RequestBinary},
		{name: "ResponseBinary type", input: "ResponseBinary", expected: ResponseBinary},
		{name: "Unknown name", input: "Invalid", wantErr: "invalid message type: Invalid"},
		{name: "Name of an undefined type", input: "Not defined", wantErr: "invalid message type: Not defined"},
		{name: "Wrong case", input: "request", wantErr: "invalid message type: request"},
		{name: "Empty name", input: "", wantErr: "invalid message type: "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ParseMessageType(tt.input)

			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, tt.expected, result)
			assert.Equal(t, tt.input, result.String())
		})
	}
}
