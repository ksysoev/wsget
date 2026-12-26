package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/fatih/color"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNewExecutionContext(t *testing.T) {
	tests := []struct {
		cli        *CLI
		outputFile *bytes.Buffer
		name       string
	}{
		{
			name: "Valid CLI and OutputFile",
			cli: &CLI{
				inputStream: make(chan KeyEvent),
			},
			outputFile: &bytes.Buffer{},
		},
		{
			name:       "Nil CLI",
			cli:        nil,
			outputFile: &bytes.Buffer{},
		},
		{
			name:       "Nil OutputFile",
			cli:        &CLI{},
			outputFile: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executionContext := newExecutionContext(context.Background(), tt.cli, tt.outputFile)
			assert.Equal(t, tt.cli, executionContext.cli, "CLI should match the input CLI")
			assert.Equal(t, tt.outputFile, executionContext.outputFile, "Output file should match the input outputFile")
		})
	}
}

// sessionKey marks the context of a test session.
type sessionKey struct{}

// sessionContext returns a context that inSession recognizes, also in the contexts derived from it.
func sessionContext(t *testing.T) context.Context {
	t.Helper()

	return context.WithValue(t.Context(), sessionKey{}, true)
}

// inSession matches a context derived from sessionContext.
func inSession() any {
	return mock.MatchedBy(func(ctx context.Context) bool {
		return ctx.Value(sessionKey{}) == true
	})
}

func TestExecutionContext_SendRequest(t *testing.T) {
	tests := []struct {
		name        string
		setupCLI    func() *CLI
		req         string
		expectError bool
	}{
		{
			name: "Valid request",
			setupCLI: func() *CLI {
				mockWsConn := NewMockConnectionHandler(t)
				mockWsConn.EXPECT().Send(inSession(), "valid request").Return(nil)

				return &CLI{
					wsConn: mockWsConn,
				}
			},
			req:         "valid request",
			expectError: false,
		},
		{
			name: "Send failure",
			setupCLI: func() *CLI {
				mockWsConn := NewMockConnectionHandler(t)
				mockWsConn.EXPECT().Send(inSession(), "invalid request").Return(fmt.Errorf("send error"))

				return &CLI{
					wsConn: mockWsConn,
				}
			},
			req:         "invalid request",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli := tt.setupCLI()
			ec := &executionContext{
				cli: cli,
				ctx: sessionContext(t),
			}

			err := ec.SendRequest(tt.req)
			if tt.expectError {
				assert.Error(t, err, "Expected error but got none")
			} else {
				assert.NoError(t, err, "Did not expect an error")
			}
		})
	}
}

func TestExecutionContext_Print(t *testing.T) {
	tests := []struct {
		name        string
		data        string
		attributes  []color.Attribute
		expectError bool
	}{
		{
			name:       "Valid case with no attributes",
			data:       "test data",
			attributes: nil,
		},
		{
			name:       "Valid case with attributes",
			data:       "colored data",
			attributes: []color.Attribute{color.FgBlue, color.Bold},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := &bytes.Buffer{}
			cli := &CLI{output: output}
			ec := &executionContext{
				cli: cli,
			}

			err := ec.Print(tt.data, tt.attributes...)
			if tt.expectError {
				assert.Error(t, err, "Expected error but got none")
			} else {
				assert.NoError(t, err, "Did not expect an error")
				assert.Contains(t, output.String(), tt.data, "Expected output to contain data")
			}
		})
	}
}

func TestExecutionContext_PrintText(t *testing.T) {
	const data = "a\x1b[2Jb\a\rc\u009b\n\té\n"

	// The colors are off by default when the tests do not run on a terminal.
	noColor := color.NoColor
	color.NoColor = false

	t.Cleanup(func() { color.NoColor = noColor })

	t.Run("kept in a pipe", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		require.NoError(t, err)

		defer func() { _ = reader.Close() }()

		err = (&executionContext{cli: &CLI{output: writer}}).PrintText(data, color.FgRed)
		require.NoError(t, writer.Close())
		require.NoError(t, err)

		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, "\x1b[31m"+data+"\x1b[0m", string(content))
	})

	t.Run("escaped on a terminal", func(t *testing.T) {
		user, program, err := pty.Open()
		require.NoError(t, err)

		defer func() {
			_ = program.Close()
			_ = user.Close()
		}()

		require.NoError(t, (&executionContext{cli: &CLI{output: program}}).PrintText(data, color.FgRed))

		// The terminal adds a carriage return before every newline.
		want := "\x1b[31m" + `a\u001b[2Jb\u0007\u000dc\u009b` + "\r\n\té\r\n\x1b[0m"
		shown := make([]byte, len(want))

		_, err = io.ReadFull(user, shown)
		require.NoError(t, err)
		assert.Equal(t, want, string(shown))
	})
}

func TestExecutionContext_EditorMode(t *testing.T) {
	mockEditor := NewMockEditor(t)
	ctx := context.Background()

	mockEditor.EXPECT().Edit(mock.Anything, "test").Return("test", nil)

	ec := &executionContext{
		ctx: ctx,
		cli: &CLI{
			editor: mockEditor,
		},
	}

	res, err := ec.EditorMode("test")
	assert.NoError(t, err, "Expected no error")
	assert.Equal(t, "test", res, "Expected response to match")
}

func TestExecutionContext_CommandMode(t *testing.T) {
	mockEditor := NewMockEditor(t)
	ctx := context.Background()

	mockEditor.EXPECT().CommandMode(ctx, "test").Return("test", nil)

	ec := &executionContext{
		ctx: ctx,
		cli: &CLI{
			editor: mockEditor,
		},
	}

	res, err := ec.CommandMode("test")
	assert.NoError(t, err, "Expected no error")
	assert.Equal(t, "test", res, "Expected response to match")
}

func TestExecutionContext_CreateCommand(t *testing.T) {
	mockFactory := NewMockCommandFactory(t)
	ctx := context.Background()

	expectCmd := NewMockExecuter(t)

	mockFactory.EXPECT().Create("test").Return(expectCmd, nil)

	ec := &executionContext{
		ctx: ctx,
		cli: &CLI{
			cmdFactory: mockFactory,
		},
	}

	cmd, err := ec.CreateCommand("test")
	assert.NoError(t, err, "Expected no error")
	assert.Equal(t, expectCmd, cmd, "Expected command to match")
}

func TestExecutionContext_WaitForResponse(t *testing.T) {
	tests := []struct {
		setupCLI       func(ctx context.Context) *CLI
		name           string
		expectedResult Message
		timeout        time.Duration
		expectError    bool
	}{
		{
			name:    "Valid response within timeout",
			timeout: 2 * time.Second,
			setupCLI: func(_ context.Context) *CLI {
				msgChan := make(chan Message, 1)
				msgChan <- Message{Type: Response, Data: "Response Data"}

				return &CLI{
					messages: msgChan,
				}
			},
			expectedResult: Message{Type: Response, Data: "Response Data"},
			expectError:    false,
		},
		{
			name:    "Timeout exceeded",
			timeout: 1 * time.Millisecond,
			setupCLI: func(_ context.Context) *CLI {
				msgChan := make(chan Message, 1)

				go func() {
					time.Sleep(2 * time.Second)

					msgChan <- Message{Type: Response, Data: "Response Data"}
				}()

				return &CLI{
					messages: msgChan,
				}
			},
			expectedResult: Message{},
			expectError:    true,
		},
		{
			name:    "Error from CLI",
			timeout: 1 * time.Millisecond,
			setupCLI: func(_ context.Context) *CLI {
				msgChan := make(chan Message, 1)

				go func() {
					time.Sleep(1 * time.Second)

					msgChan <- Message{Type: Response, Data: "Response Data"}
				}()

				return &CLI{
					messages: msgChan,
				}
			},
			expectedResult: Message{},
			expectError:    true,
		},
		{
			name:    "Zero timeout with valid response",
			timeout: 0,
			setupCLI: func(_ context.Context) *CLI {
				msgChan := make(chan Message, 1)
				msgChan <- Message{Type: Request, Data: "Immediate Response"}

				return &CLI{
					messages: msgChan,
				}
			},
			expectedResult: Message{Type: Request, Data: "Immediate Response"},
			expectError:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			cli := tt.setupCLI(ctx)
			ec := &executionContext{
				cli: cli,
				ctx: ctx,
			}

			result, err := ec.WaitForResponse(tt.timeout)
			if tt.expectError {
				assert.Error(t, err, "Expected an error but got none")
			} else {
				assert.NoError(t, err, "Did not expect an error but got one")
				assert.Equal(t, tt.expectedResult, result, "Expected result to match")
			}
		})
	}
}

func TestExecutionContext_PrintToFile(t *testing.T) {
	tests := []struct {
		setupOutput    func() io.Writer
		name           string
		data           string
		expectedOutput string
		expectedError  bool
	}{
		{
			name: "Valid output file",
			setupOutput: func() io.Writer {
				return &bytes.Buffer{}
			},
			data:           "test data",
			expectedError:  false,
			expectedOutput: "test data\n",
		},
		{
			name: "Nil output file",
			setupOutput: func() io.Writer {
				return nil
			},
			data:           "test data",
			expectedError:  false,
			expectedOutput: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := tt.setupOutput()

			ec := &executionContext{
				outputFile: output,
			}

			err := ec.PrintToFile(tt.data)
			if tt.expectedError {
				assert.Error(t, err, "Expected an error but didn't get one")
			} else {
				assert.NoError(t, err, "Did not expect an error but got one")
			}

			if buf, ok := output.(*bytes.Buffer); ok {
				assert.Equal(t, tt.expectedOutput, buf.String(), "Unexpected output in buffer")
			}
		})
	}
}

func TestExecutionContext_PrintToFile_ControlCharacters(t *testing.T) {
	const data = "a\x1b[2Jb\rc\u009b\r\n\té"

	t.Run("kept in a regular file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "output.txt")

		file, err := os.Create(path)
		require.NoError(t, err)

		defer func() { _ = file.Close() }()

		require.NoError(t, (&executionContext{outputFile: file}).PrintToFile(data))

		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, data+"\n", string(content))
	})

	t.Run("kept in a pipe", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		require.NoError(t, err)

		defer func() { _ = reader.Close() }()

		err = (&executionContext{outputFile: writer}).PrintToFile(data)
		require.NoError(t, writer.Close())
		require.NoError(t, err)

		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, data+"\n", string(content))
	})

	t.Run("escaped on a terminal", func(t *testing.T) {
		user, program, err := pty.Open()
		require.NoError(t, err)

		defer func() {
			_ = program.Close()
			_ = user.Close()
		}()

		require.NoError(t, (&executionContext{outputFile: program}).PrintToFile(data))

		// The terminal adds a carriage return of its own before every newline.
		want := `a\u001b[2Jb\u000dc\u009b` + "\r\r\n\té\r\n"
		shown := make([]byte, len(want))

		_, err = io.ReadFull(user, shown)
		require.NoError(t, err)
		assert.Equal(t, want, string(shown))
	})
}

func TestExecutionContext_FormatMessage(t *testing.T) {
	tests := []struct {
		setupCLI    func() *CLI
		name        string
		expected    string
		message     Message
		noColor     bool
		expectError bool
	}{
		{
			name:    "Successful formatting for file without color",
			message: Message{Type: Response, Data: "File formatting"},
			noColor: true,
			setupCLI: func() *CLI {
				mockFormatter := NewMockFormater(t)
				mockFormatter.EXPECT().FormatForFile(Response, "File formatting").Return("Formatted for file", nil)

				return &CLI{
					formater: mockFormatter,
				}
			},
			expectError: false,
			expected:    "Formatted for file",
		},
		{
			name:    "Error during formatting for file without color",
			message: Message{Type: Request, Data: "File error case"},
			noColor: true,
			setupCLI: func() *CLI {
				mockFormatter := NewMockFormater(t)
				mockFormatter.EXPECT().FormatForFile(Request, "File error case").Return("", fmt.Errorf("formatting error"))

				return &CLI{
					formater: mockFormatter,
				}
			},
			expectError: true,
			expected:    "",
		},
		{
			name:    "Successful formatting for message with color",
			message: Message{Type: Response, Data: "Colored message"},
			noColor: false,
			setupCLI: func() *CLI {
				mockFormatter := NewMockFormater(t)
				mockFormatter.EXPECT().FormatMessage(Response, "Colored message").Return("Formatted with color", nil)

				return &CLI{
					formater: mockFormatter,
				}
			},
			expectError: false,
			expected:    "Formatted with color",
		},
		{
			name:    "Error during formatting for message with color",
			message: Message{Type: Request, Data: "Colored error case"},
			noColor: false,
			setupCLI: func() *CLI {
				mockFormatter := NewMockFormater(t)
				mockFormatter.EXPECT().FormatMessage(Request, "Colored error case").Return("", fmt.Errorf("color formatting error"))

				return &CLI{
					formater: mockFormatter,
				}
			},
			expectError: true,
			expected:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli := tt.setupCLI()
			ec := &executionContext{
				cli: cli,
			}

			result, err := ec.FormatMessage(tt.message, tt.noColor)
			if tt.expectError {
				assert.Error(t, err, "Expected error but got none")
			} else {
				assert.NoError(t, err, "Did not expect error but got one")
				assert.Equal(t, tt.expected, result, "Expected formatted message does not match")
			}
		})
	}
}

func TestExecutionContext_Ping(t *testing.T) {
	mockWsConn := NewMockConnectionHandler(t)

	mockWsConn.EXPECT().Ping(mock.Anything).Return(nil)

	excCtx := &executionContext{
		ctx: t.Context(),
		cli: &CLI{
			wsConn: mockWsConn,
		},
	}

	err := excCtx.Ping()

	assert.NoError(t, err, "Expected no error on Ping")
}

func TestExecutionContext_Ping_Failure(t *testing.T) {
	mockWsConn := NewMockConnectionHandler(t)

	mockWsConn.EXPECT().Ping(mock.Anything).Return(assert.AnError)

	excCtx := &executionContext{
		ctx: t.Context(),
		cli: &CLI{
			wsConn: mockWsConn,
		},
	}

	err := excCtx.Ping()

	assert.ErrorIs(t, err, assert.AnError)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
}

// newPingCLI creates a CLI whose connection mock exposes the message callback, the
// way the connection's read loop sees it.
func newPingCLI(t *testing.T) (*CLI, *MockConnectionHandler, func(context.Context, []byte, bool)) {
	t.Helper()

	wsConn := NewMockConnectionHandler(t)

	var onMessage func(context.Context, []byte, bool)

	wsConn.EXPECT().SetOnMessage(mock.Anything).Run(func(f func(context.Context, []byte, bool)) {
		onMessage = f
	})

	editor := NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)

	cli := NewCLI(NewMockCommandFactory(t), wsConn, &bytes.Buffer{}, editor, NewMockFormater(t))

	return cli, wsConn, onMessage
}

func TestExecutionContext_Ping_HoldsMessagesDeliveredBeforePong(t *testing.T) {
	cli, wsConn, onMessage := newPingCLI(t)

	// The read loop delivers each message synchronously and only then can it see the
	// pong, so the ping returns after both messages were taken from it.
	wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(func(ctx context.Context) error {
		onMessage(ctx, []byte("first"), false)
		onMessage(ctx, []byte{0x01, 0x02}, true)

		return ctx.Err()
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	excCtx := newExecutionContext(ctx, cli, nil)

	require.NoError(t, excCtx.Ping())

	// No new message arrives: the waits below are served from the held ones, in
	// arrival order.
	msg, err := excCtx.WaitForResponse(time.Second)
	require.NoError(t, err)
	assert.Equal(t, Message{Type: Response, Data: "first"}, msg)

	msg, err = excCtx.WaitForResponse(time.Second)
	require.NoError(t, err)
	assert.Equal(t, Message{Type: ResponseBinary, Data: "AQI="}, msg)

	_, err = excCtx.WaitForResponse(10 * time.Millisecond)
	assert.ErrorIs(t, err, context.DeadlineExceeded, "no message should be left")
}

func TestExecutionContext_Ping_Timeout(t *testing.T) {
	cli, wsConn, _ := newPingCLI(t)

	assert.Equal(t, 10*time.Second, cli.pingTimeout, "ping limit of a new CLI")

	const limit = 50 * time.Millisecond

	cli.pingTimeout = limit

	// The server never answers: the ping only returns when its context is done.
	wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(func(ctx context.Context) error {
		<-ctx.Done()

		return fmt.Errorf("failed to send ping: %w", ctx.Err())
	})

	excCtx := newExecutionContext(t.Context(), cli, nil)

	start := time.Now()
	err := excCtx.Ping()
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.EqualError(t, err, "no pong received within 50ms: context deadline exceeded")
	assert.GreaterOrEqual(t, elapsed, limit)
	assert.Less(t, elapsed, 5*time.Second)
}

func TestExecutionContext_Ping_ContextCancelled(t *testing.T) {
	cli, wsConn, _ := newPingCLI(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// The connection does not report a failure caused by a cancelled context.
	wsConn.EXPECT().Ping(mock.Anything).RunAndReturn(func(pingCtx context.Context) error {
		cancel()
		<-pingCtx.Done()

		return nil
	})

	err := newExecutionContext(ctx, cli, nil).Ping()

	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
}

func TestExecutionContext_Sleep_FullDuration(t *testing.T) {
	const duration = 50 * time.Millisecond

	excCtx := newExecutionContext(t.Context(), &CLI{}, nil)

	start := time.Now()
	err := excCtx.Sleep(duration)
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.GreaterOrEqual(t, elapsed, duration)
	assert.Less(t, elapsed, 5*time.Second)
}

func TestExecutionContext_Sleep_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	excCtx := newExecutionContext(ctx, &CLI{}, nil)

	timer := time.AfterFunc(20*time.Millisecond, cancel)
	defer timer.Stop()

	start := time.Now()
	err := excCtx.Sleep(time.Minute)
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.EqualError(t, err, "sleep interrupted: context canceled")
	assert.Less(t, elapsed, 5*time.Second)
}

func TestExecutionContext_Sleep_ContextAlreadyCancelled(t *testing.T) {
	tests := []struct {
		name     string
		duration time.Duration
	}{
		{name: "zero duration", duration: 0},
		{name: "long duration", duration: time.Minute},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			excCtx := newExecutionContext(ctx, &CLI{}, nil)

			start := time.Now()
			err := excCtx.Sleep(tt.duration)
			elapsed := time.Since(start)

			require.ErrorIs(t, err, context.Canceled)
			assert.Less(t, elapsed, 5*time.Second)
		})
	}
}

func TestExecutionContext_SendBinaryRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		sendErr     error
		expectedErr error
		name        string
		data        []byte
	}{
		{
			name:        "Success",
			data:        []byte("test"),
			sendErr:     nil,
			expectedErr: nil,
		},
		{
			name:        "Error",
			data:        []byte("test"),
			sendErr:     assert.AnError,
			expectedErr: assert.AnError,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockWsConn := NewMockConnectionHandler(t)
			mockWsConn.EXPECT().SendBinary(inSession(), tt.data).Return(tt.sendErr)

			excCtx := &executionContext{
				ctx: sessionContext(t),
				cli: &CLI{
					wsConn: mockWsConn,
				},
			}

			err := excCtx.SendBinaryRequest(tt.data)
			assert.ErrorIs(t, err, tt.expectedErr)
		})
	}
}

func TestExecutionContext_BinaryMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		editorErr      error
		expectedErr    error
		name           string
		editorResult   string
		expectedResult string
	}{
		{
			name:           "Success",
			editorResult:   "dGVzdA==",
			editorErr:      nil,
			expectedResult: "dGVzdA==",
			expectedErr:    nil,
		},
		{
			name:           "Error",
			editorResult:   "",
			editorErr:      assert.AnError,
			expectedResult: "",
			expectedErr:    assert.AnError,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockEditor := NewMockEditor(t)
			mockEditor.EXPECT().BinaryEdit(mock.Anything, "").Return(tt.editorResult, tt.editorErr)

			excCtx := &executionContext{
				ctx: t.Context(),
				cli: &CLI{
					editor: mockEditor,
				},
			}

			result, err := excCtx.BinaryMode("")
			assert.ErrorIs(t, err, tt.expectedErr)
			assert.Equal(t, tt.expectedResult, result)
		})
	}
}
