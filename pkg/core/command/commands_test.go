package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/fatih/color"
	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestExit_Execute(t *testing.T) {
	c := NewExit()

	_, err := c.Execute(nil)
	if err == nil {
		t.Errorf("Exit.Execute() error = %v, wantErr %v", err, true)
	}

	if !errors.Is(err, core.ErrInterrupted) {
		t.Errorf("Exit.Execute() error = %v, wantErr interrupted", err)
	}

	if !errors.Is(err, core.ErrExit) {
		t.Errorf("Exit.Execute() error = %v, wantErr exit", err)
	}
}

func TestPrintMsg_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mockFormatError  error
		mockPrintError   error
		name             string
		mockFormatOutput string
		expectedErr      string
		message          core.Message
	}{
		{
			name: "RequestMessage_Success",
			message: core.Message{
				Type: core.Request,
				Data: "test request",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted request",
			mockPrintError:   nil,
			expectedErr:      "",
		},
		{
			name: "ResponseMessage_Success",
			message: core.Message{
				Type: core.Response,
				Data: "test response",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted response",
			mockPrintError:   nil,
			expectedErr:      "",
		},
		{
			name: "UnsupportedMessageType",
			message: core.Message{
				Type: core.MessageType(5),
				Data: "unsupported",
			},
			expectedErr: "unsupported message type",
		},
		{
			name: "FormatMessage_Error",
			message: core.Message{
				Type: core.Request,
				Data: "test request",
			},
			mockFormatError: fmt.Errorf("format error"),
			expectedErr:     "fail to format message: format error",
		},
		{
			name: "Print_Error",
			message: core.Message{
				Type: core.Request,
				Data: "test request",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted request",
			mockPrintError:   fmt.Errorf("print error"),
			expectedErr:      "fail to print message: print error",
		},
		{
			name: "PrintToFile_Error",
			message: core.Message{
				Type: core.Request,
				Data: "test request",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted request",
			mockPrintError:   nil,
			expectedErr:      "",
		},
		{
			name: "FormatForFile_Error",
			message: core.Message{
				Type: core.Request,
				Data: "test request",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted request",
			mockPrintError:   nil,
			expectedErr:      "",
		},
		{
			name: "RequestBinaryMessage_Success",
			message: core.Message{
				Type: core.RequestBinary,
				Data: "dGVzdA==",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted binary request",
			mockPrintError:   nil,
			expectedErr:      "",
		},
		{
			name: "ResponseBinaryMessage_Success",
			message: core.Message{
				Type: core.ResponseBinary,
				Data: "dGVzdA==",
			},
			mockFormatError:  nil,
			mockFormatOutput: "formatted binary response",
			mockPrintError:   nil,
			expectedErr:      "",
		},
	}

	for _, tt := range tests {
		tt := tt // capture range variable
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := core.NewMockExecutionContext(t)
			exCtx.EXPECT().
				FormatMessage(tt.message, false).
				Return(tt.mockFormatOutput, tt.mockFormatError).
				Maybe()

			exCtx.EXPECT().
				FormatMessage(tt.message, true).
				Return(tt.mockFormatOutput, tt.mockFormatError).
				Maybe()

			if tt.mockFormatError == nil {
				switch tt.message.Type {
				case core.Request:
					exCtx.EXPECT().
						Print("->\n", color.FgGreen).
						Return(tt.mockPrintError).
						Maybe()
				case core.Response:
					exCtx.EXPECT().
						Print("<-\n", color.FgRed).
						Return(tt.mockPrintError).
						Maybe()
				case core.RequestBinary:
					exCtx.EXPECT().
						Print("0101 ->\n", color.FgGreen).
						Return(tt.mockPrintError).
						Maybe()
				case core.ResponseBinary:
					exCtx.EXPECT().
						Print("0101 <-\n", color.FgRed).
						Return(tt.mockPrintError).
						Maybe()
				}
			}

			if tt.mockPrintError == nil && tt.mockFormatError == nil {
				exCtx.EXPECT().
					Print(tt.mockFormatOutput + "\n").
					Return(tt.mockPrintError).
					Maybe()
				exCtx.EXPECT().
					PrintToFile(tt.mockFormatOutput + "\n").
					Return(tt.mockPrintError).
					Maybe()
			}

			cmd := NewPrintMsg(tt.message)
			_, err := cmd.Execute(exCtx)

			if tt.expectedErr != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestCmdEdit_Execute(t *testing.T) {
	t.Parallel()

	nextCmd := NewPrintMsg(core.Message{Type: core.Request, Data: "mock"})

	tests := []struct {
		setup       func(exCtx *core.MockExecutionContext)
		expectedCmd core.Executer
		expectedErr error
		name        string
	}{
		{
			name: "valid command",
			setup: func(exCtx *core.MockExecutionContext) {
				exCtx.EXPECT().CommandMode("").Return("test-command", nil)
				exCtx.EXPECT().CreateCommand("test-command").Return(nextCmd, nil)
			},
			expectedCmd: nextCmd,
		},
		{
			name: "invalid command is reported and is not an error",
			setup: func(exCtx *core.MockExecutionContext) {
				exCtx.EXPECT().CommandMode("").Return("wiat 5", nil)
				exCtx.EXPECT().CreateCommand("wiat 5").Return(nil, &ErrUnknownCommand{"wiat"})
				exCtx.EXPECT().PrintText("Invalid command: wiat 5 (unknown command: wiat)\n", color.FgRed).Return(nil)
			},
		},
		{
			name: "failure to report an invalid command",
			setup: func(exCtx *core.MockExecutionContext) {
				exCtx.EXPECT().CommandMode("").Return("wiat 5", nil)
				exCtx.EXPECT().CreateCommand("wiat 5").Return(nil, &ErrUnknownCommand{"wiat"})
				exCtx.EXPECT().PrintText(mock.Anything, color.FgRed).Return(assert.AnError)
			},
			expectedErr: assert.AnError,
		},
		{
			name: "empty command",
			setup: func(exCtx *core.MockExecutionContext) {
				exCtx.EXPECT().CommandMode("").Return("", nil)
			},
		},
		{
			name: "command mode fails",
			setup: func(exCtx *core.MockExecutionContext) {
				exCtx.EXPECT().CommandMode("").Return("", core.ErrInterrupted)
			},
			expectedErr: core.ErrInterrupted,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := core.NewMockExecutionContext(t)
			tt.setup(exCtx)

			cmd, err := NewCmdEdit().Execute(exCtx)

			assert.ErrorIs(t, err, tt.expectedErr)
			assert.Equal(t, tt.expectedCmd, cmd)
		})
	}
}

// TestCmdEdit_InvalidCommandKeepsSessionRunning runs a real CLI with the real command factory:
// after each command that can't be created the session must still serve the next key event.
func TestCmdEdit_InvalidCommandKeepsSessionRunning(t *testing.T) {
	t.Parallel()

	invalid := map[string]string{
		"wiat 5":        "unknown command: wiat",
		"wait abc":      "invalid timeout: abc",
		"send":          "empty request",
		"repeat 2 wiat": "unknown command: wiat",
		"sendbin abc":   "invalid base64: illegal base64 data at input byte 0",

		"repeat 2 sendbin abc": "invalid base64: illegal base64 data at input byte 0",
	}

	for raw, reason := range invalid {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()

			wsConn := core.NewMockConnectionHandler(t)
			wsConn.EXPECT().SetOnMessage(mock.Anything)
			wsConn.EXPECT().Ping(mock.Anything).Return(nil).Once()

			editor := core.NewMockEditor(t)
			editor.EXPECT().SetInput(mock.Anything)
			editor.EXPECT().CommandMode(mock.Anything, "").Return(raw, nil).Once()
			editor.EXPECT().CommandMode(mock.Anything, "").Return("ping", nil).Once()

			var output bytes.Buffer

			cli := core.NewCLI(NewFactory(nil), wsConn, &output, editor, core.NewMockFormater(t))
			done := make(chan error, 1)

			go func() { done <- cli.Run(context.Background(), core.RunOptions{}) }()

			cli.OnKeyEvent(core.KeyEvent{Rune: ':'})
			cli.OnKeyEvent(core.KeyEvent{Rune: ':'})
			cli.OnKeyEvent(core.KeyEvent{Key: core.KeyEsc})

			select {
			case err := <-done:
				assert.ErrorIs(t, err, core.ErrExit)
				assert.Contains(t, output.String(), "Invalid command: "+raw+" ("+reason+")\n")
				assert.Contains(t, output.String(), "<- pong")
			case <-time.After(5 * time.Second):
				t.Fatal("session did not end after the exit key")
			}
		})
	}
}

func TestNewWaitForResp_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		expectedErr error
		name        string
		timeout     time.Duration
	}{
		{
			name:        "ValidTimeout",
			timeout:     5 * time.Second,
			expectedErr: nil,
		},
		{
			name:        "ZeroTimeout",
			timeout:     0,
			expectedErr: nil,
		},
		{
			name:        "ErrorTimeout",
			timeout:     5 * time.Second,
			expectedErr: errors.New("response timeout"),
		},
	}

	for _, tt := range tests {
		tt := tt // capture range variable
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var expectedMsg core.Message
			if tt.expectedErr == nil {
				expectedMsg = core.Message{Type: core.Response, Data: "test"}
			}

			exCtx := core.NewMockExecutionContext(t)
			exCtx.EXPECT().WaitForResponse(tt.timeout).Return(expectedMsg, tt.expectedErr)

			cmd := NewWaitForResp(tt.timeout)

			cmd1, err := cmd.Execute(exCtx)

			if tt.expectedErr != nil {
				assert.ErrorIs(t, err, tt.expectedErr)
				assert.Nil(t, cmd1)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, NewPrintMsg(expectedMsg), cmd1)
			}
		})
	}
}

func TestSequence_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		expectedNextCmd  core.Executer
		mockExecutionCtx func(t *testing.T) core.ExecutionContext
		name             string
		subCommands      []core.Executer
		expectedErr      bool
	}{
		{
			name:            "AllSubCommandsExecuteSuccessfully",
			subCommands:     []core.Executer{NewSleepCommand(time.Millisecond), NewSleepCommand(time.Millisecond)},
			expectedNextCmd: nil,
			expectedErr:     false,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().Sleep(time.Millisecond).Return(nil).Times(2)

				return exCtx
			},
		},
		{
			name: "SubCommandReturnsAnotherCommand",
			subCommands: []core.Executer{
				NewSleepCommand(time.Millisecond),
				NewCmdEdit(),
			},
			expectedNextCmd: nil,
			expectedErr:     false,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)

				exCtx.EXPECT().Sleep(time.Millisecond).Return(nil).Once()
				exCtx.EXPECT().CommandMode("").Return("sleep 0", nil)
				exCtx.EXPECT().CreateCommand("sleep 0").Return(NewSleepCommand(0), nil)
				exCtx.EXPECT().Sleep(time.Duration(0)).Return(nil).Once()

				return exCtx
			},
		},
		{
			name: "SubCommandFailsWithError",
			subCommands: []core.Executer{
				NewExit(),
			},
			expectedNextCmd: nil,
			expectedErr:     true,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				return core.NewMockExecutionContext(t)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := tt.mockExecutionCtx(t)
			seq := NewSequence(tt.subCommands)
			nextCmd, err := seq.Execute(exCtx)

			if tt.expectedErr {
				assert.Error(t, err)
				assert.Nil(t, nextCmd)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedNextCmd, nextCmd)
			}
		})
	}
}

func TestRepeat_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		subCommand           core.Executer
		expectedErr          error
		mockExecutionContext func(t *testing.T) core.ExecutionContext
		name                 string
		times                int
	}{
		{
			name:        "SubCommandExecutesOnce",
			times:       1,
			subCommand:  NewSleepCommand(1 * time.Millisecond),
			expectedErr: nil,
			mockExecutionContext: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().Sleep(1 * time.Millisecond).Return(nil).Once()

				return exCtx
			},
		},
		{
			name:        "SubCommandExecutesMultipleTimes",
			times:       3,
			subCommand:  NewSleepCommand(1 * time.Millisecond),
			expectedErr: nil,
			mockExecutionContext: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().Sleep(1 * time.Millisecond).Return(nil).Times(3)

				return exCtx
			},
		},
		{
			name:        "SleepInterruptedStopsRepeat",
			times:       3,
			subCommand:  NewSleepCommand(time.Minute),
			expectedErr: assert.AnError,
			mockExecutionContext: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				// The first sleep fails, so the remaining iterations must not run.
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().Sleep(time.Minute).Return(assert.AnError).Once()

				return exCtx
			},
		},
		{
			name:        "SubCommandFails",
			times:       2,
			subCommand:  NewWaitForResp(1 * time.Millisecond),
			expectedErr: assert.AnError,
			mockExecutionContext: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().WaitForResponse(1*time.Millisecond).Return(core.Message{}, assert.AnError)

				return exCtx
			},
		},
		{
			name:        "ZeroExecutions",
			times:       0,
			subCommand:  NewPrintMsg(core.Message{Type: core.Request, Data: "skip"}),
			expectedErr: nil,
			mockExecutionContext: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				// Nothing should be called
				return core.NewMockExecutionContext(t)
			},
		},
	}

	for _, tt := range tests {
		tt := tt // capture range variable
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := tt.mockExecutionContext(t)
			repeatCmd := NewRepeatCommand(tt.times, tt.subCommand)

			nextCmd, err := repeatCmd.Execute(exCtx)

			if tt.expectedErr != nil {
				assert.Error(t, err)
				assert.Nil(t, nextCmd)
				assert.ErrorIs(t, err, tt.expectedErr)
			} else {
				assert.NoError(t, err)
				assert.Nil(t, nextCmd)
			}
		})
	}
}

func TestSleep_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		sleepErr error
		name     string
		duration time.Duration
	}{
		{
			name:     "WaitsThroughExecutionContext",
			duration: 60 * time.Second,
			sleepErr: nil,
		},
		{
			name:     "ZeroDuration",
			duration: 0,
			sleepErr: nil,
		},
		{
			name:     "SleepErrorIsPassedThrough",
			duration: 60 * time.Second,
			sleepErr: assert.AnError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := core.NewMockExecutionContext(t)
			exCtx.EXPECT().Sleep(tt.duration).Return(tt.sleepErr).Once()

			nextCmd, err := NewSleepCommand(tt.duration).Execute(exCtx)

			assert.Nil(t, nextCmd)

			if tt.sleepErr != nil {
				assert.ErrorIs(t, err, tt.sleepErr)
				assert.Equal(t, tt.sleepErr, err, "the error must not be wrapped")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestEdit_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		expectedErr      error
		expectedNextCmd  core.Executer
		mockExecutionCtx func(t *testing.T) core.ExecutionContext
		name             string
		mockContent      string
	}{
		{
			name:            "SuccessfulExecution",
			mockContent:     "test-content",
			expectedErr:     nil,
			expectedNextCmd: NewSend("test-response"),
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().EditorMode("test-content").Return("test-response", nil)

				return exCtx
			},
		},
		{
			name:            "EditorModeError",
			mockContent:     "error-content",
			expectedErr:     assert.AnError,
			expectedNextCmd: nil,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().EditorMode("error-content").Return("", assert.AnError)

				return exCtx
			},
		},
		{
			name:            "EmptyResponseFromEditor",
			mockContent:     "test-content",
			expectedErr:     nil,
			expectedNextCmd: nil,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().EditorMode("test-content").Return("", nil)

				return exCtx
			},
		},
	}

	for _, tt := range tests {
		tt := tt // capture range variable
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := tt.mockExecutionCtx(t)
			cmd := NewEdit(tt.mockContent)

			nextCmd, err := cmd.Execute(exCtx)

			if tt.expectedErr != nil {
				assert.ErrorIs(t, err, tt.expectedErr)
				assert.Nil(t, nextCmd)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedNextCmd, nextCmd)
			}
		})
	}
}

func TestSend_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		expectedErr      error
		expectedNextCmd  core.Executer
		mockExecutionCtx func(t *testing.T, mockRequest string) core.ExecutionContext
		name             string
		mockRequest      string
	}{
		{
			name:        "SuccessfulExecution",
			mockRequest: "test-request",
			expectedErr: nil,
			expectedNextCmd: NewPrintMsg(core.Message{
				Type: core.Request, Data: "test-request",
			}),
			mockExecutionCtx: func(t *testing.T, mockRequest string) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().SendRequest(mockRequest).Return(nil)

				return exCtx
			},
		},
		{
			name:            "SendRequestError",
			mockRequest:     "error-request",
			expectedErr:     assert.AnError,
			expectedNextCmd: nil,
			mockExecutionCtx: func(t *testing.T, mockRequest string) core.ExecutionContext {
				t.Helper()

				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().SendRequest(mockRequest).Return(assert.AnError)

				return exCtx
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := tt.mockExecutionCtx(t, tt.mockRequest)
			cmd := NewSend(tt.mockRequest)

			nextCmd, err := cmd.Execute(exCtx)

			if tt.expectedErr != nil {
				assert.ErrorIs(t, err, tt.expectedErr)
				assert.Nil(t, nextCmd)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedNextCmd, nextCmd)
			}
		})
	}
}

func TestInputFileCommand_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		expectedNextCmd core.Executer
		mockCreateCmd   func(cmd string) (core.Executer, error)
		prepareFile     func(t *testing.T, filePath, content string)
		cleanupFile     func(filePath string)
		name            string
		filePath        string
		fileContent     string
		expectedErr     bool
	}{
		{
			name:        "SuccessfulFileReadAndCommandExecution",
			filePath:    "test-file.yaml",
			fileContent: "- print-msg-1\n- print-msg-2\n",
			mockCreateCmd: func(cmd string) (core.Executer, error) {
				return NewPrintMsg(core.Message{Type: core.Request, Data: cmd}), nil
			},
			expectedErr: false,
			expectedNextCmd: NewSequence([]core.Executer{
				NewPrintMsg(core.Message{Type: core.Request, Data: "print-msg-1"}),
				NewPrintMsg(core.Message{Type: core.Request, Data: "print-msg-2"}),
			}),
			prepareFile: func(t *testing.T, filePath string, content string) {
				t.Helper()

				err := os.WriteFile(filePath, []byte(content), 0o600)
				assert.NoError(t, err)
			},
			cleanupFile: func(filePath string) {
				_ = os.Remove(filePath)
			},
		},
		{
			name:            "InvalidFilePath",
			filePath:        "invalid-file.yaml",
			fileContent:     "",
			mockCreateCmd:   nil,
			expectedErr:     true,
			expectedNextCmd: nil,
			prepareFile:     func(_ *testing.T, _ string, _ string) {}, // No file preparation
			cleanupFile:     func(_ string) {},                         // No cleanup needed
		},
		{
			name:        "InvalidYAMLContent",
			filePath:    "invalid-yaml-file.yaml",
			fileContent: "not-a-valid-yaml",
			mockCreateCmd: func(_ string) (core.Executer, error) {
				return nil, nil
			},
			expectedErr:     true,
			expectedNextCmd: nil,
			prepareFile: func(t *testing.T, filePath string, content string) {
				t.Helper()

				err := os.WriteFile(filePath, []byte(content), 0o600)
				assert.NoError(t, err)
			},
			cleanupFile: func(filePath string) {
				_ = os.Remove(filePath)
			},
		},
		{
			name:        "CommandCreationError",
			filePath:    "commands.yaml",
			fileContent: "- valid-command\n- invalid-command\n",
			mockCreateCmd: func(cmd string) (core.Executer, error) {
				if cmd == "valid-command" {
					return NewPrintMsg(core.Message{Type: core.Request, Data: cmd}), nil
				}

				return nil, assert.AnError
			},
			expectedErr:     true,
			expectedNextCmd: nil,
			prepareFile: func(t *testing.T, filePath string, content string) {
				t.Helper()

				err := os.WriteFile(filePath, []byte(content), 0o600)
				assert.NoError(t, err)
			},
			cleanupFile: func(filePath string) {
				_ = os.Remove(filePath)
			},
		},
	}

	for _, tt := range tests {
		tt := tt // capture range variable
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Prepare environment
			if tt.prepareFile != nil {
				tt.prepareFile(t, tt.filePath, tt.fileContent)
			}

			if tt.cleanupFile != nil {
				defer tt.cleanupFile(tt.filePath)
			}

			// Mock execution context
			exCtx := core.NewMockExecutionContext(t)
			if tt.mockCreateCmd != nil {
				exCtx.EXPECT().CreateCommand(mock.Anything).RunAndReturn(tt.mockCreateCmd).Maybe()
			}

			// Execute InputFileCommand
			cmd := NewInputFileCommand(tt.filePath)
			nextCmd, err := cmd.Execute(exCtx)

			// Assertions
			if tt.expectedErr {
				assert.Error(t, err)
				assert.Nil(t, nextCmd)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedNextCmd, nextCmd)
			}
		})
	}
}

func TestPingExecute_Success(t *testing.T) {
	cmd := NewPingCommand()

	exCtx := core.NewMockExecutionContext(t)

	exCtx.EXPECT().Ping().Return(nil)
	exCtx.EXPECT().Print(mock.Anything, color.FgGreen).Return(nil)
	exCtx.EXPECT().Print(mock.Anything, color.FgRed).Return(nil)
	nextCmd, err := cmd.Execute(exCtx)

	assert.Nil(t, nextCmd)
	assert.NoError(t, err)
}

func TestPingExecute_Failure(t *testing.T) {
	cmd := NewPingCommand()

	exCtx := core.NewMockExecutionContext(t)

	exCtx.EXPECT().Print(mock.Anything, color.FgGreen).Return(nil)
	exCtx.EXPECT().Ping().Return(assert.AnError)

	nextCmd, err := cmd.Execute(exCtx)

	assert.Nil(t, nextCmd)
	assert.ErrorIs(t, err, assert.AnError)
}

func TestSendBinary_Execute(t *testing.T) {
	t.Parallel()

	validBase64 := "dGVzdA==" // "test"
	validBytes := []byte("test")

	tests := []struct {
		mockExecutionCtx func(t *testing.T) core.ExecutionContext
		expectedNextCmd  core.Executer
		expectedErr      string
		name             string
		request          string
	}{
		{
			name:    "Success",
			request: validBase64,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().SendBinaryRequest(validBytes).Return(nil)

				return exCtx
			},
			expectedNextCmd: NewPrintMsg(core.Message{Type: core.RequestBinary, Data: validBase64}),
			expectedErr:     "",
		},
		{
			name:    "InvalidBase64",
			request: "not-valid!!!",
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				return core.NewMockExecutionContext(t)
			},
			expectedNextCmd: nil,
			expectedErr:     "failed to decode base64 request",
		},
		{
			name:    "SendBinaryRequestError",
			request: validBase64,
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().SendBinaryRequest(validBytes).Return(assert.AnError)

				return exCtx
			},
			expectedNextCmd: nil,
			expectedErr:     "failed to send binary request",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := tt.mockExecutionCtx(t)
			cmd := NewSendBinary(tt.request)
			nextCmd, err := cmd.Execute(exCtx)

			if tt.expectedErr != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErr)
				assert.Nil(t, nextCmd)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedNextCmd, nextCmd)
			}
		})
	}
}

func TestBinEdit_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mockExecutionCtx func(t *testing.T) core.ExecutionContext
		expectedNextCmd  core.Executer
		expectedErr      string
		name             string
	}{
		{
			name: "Success",
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().BinaryMode("").Return("dGVzdA==", nil)

				return exCtx
			},
			expectedNextCmd: NewSendBinary("dGVzdA=="),
			expectedErr:     "",
		},
		{
			name: "EmptyResponse",
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().BinaryMode("").Return("", nil)

				return exCtx
			},
			expectedNextCmd: nil,
			expectedErr:     "",
		},
		{
			name: "InvalidBase64 is reported and is not an error",
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().BinaryMode("").Return("abc", nil)
				exCtx.EXPECT().PrintText(
					"Invalid binary request: abc (invalid base64: illegal base64 data at input byte 0)\n", color.FgRed,
				).Return(nil)

				return exCtx
			},
		},
		{
			name: "failure to report invalid base64",
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().BinaryMode("").Return("abc", nil)
				exCtx.EXPECT().PrintText(mock.Anything, color.FgRed).Return(assert.AnError)

				return exCtx
			},
			expectedErr: "failed to print error message",
		},
		{
			name: "BinaryModeError",
			mockExecutionCtx: func(t *testing.T) core.ExecutionContext {
				t.Helper()
				exCtx := core.NewMockExecutionContext(t)
				exCtx.EXPECT().BinaryMode("").Return("", assert.AnError)

				return exCtx
			},
			expectedNextCmd: nil,
			expectedErr:     "failed to enter editor mode",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			exCtx := tt.mockExecutionCtx(t)
			cmd := NewBinEdit()
			nextCmd, err := cmd.Execute(exCtx)

			if tt.expectedErr != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErr)
				assert.Nil(t, nextCmd)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedNextCmd, nextCmd)
			}
		})
	}
}

// TestBinEdit_InvalidBase64KeepsSessionRunning runs a real CLI with the real command factory:
// after invalid base64 in the binary editor the session must still send the next binary request.
func TestBinEdit_InvalidBase64KeepsSessionRunning(t *testing.T) {
	t.Parallel()

	wsConn := core.NewMockConnectionHandler(t)
	wsConn.EXPECT().SetOnMessage(mock.Anything)
	wsConn.EXPECT().SendBinary(mock.Anything, []byte("test")).Return(nil).Once()

	editor := core.NewMockEditor(t)
	editor.EXPECT().SetInput(mock.Anything)
	editor.EXPECT().BinaryEdit(mock.Anything, "").Return("abc", nil).Once()
	editor.EXPECT().BinaryEdit(mock.Anything, "").Return("dGVzdA==", nil).Once()

	formater := core.NewMockFormater(t)
	formater.EXPECT().FormatMessage(core.RequestBinary, "dGVzdA==").Return("dGVzdA==", nil)
	formater.EXPECT().FormatForFile(core.RequestBinary, "dGVzdA==").Return("dGVzdA==", nil)

	var output bytes.Buffer

	cli := core.NewCLI(NewFactory(nil), wsConn, &output, editor, formater)
	done := make(chan error, 1)

	go func() { done <- cli.Run(context.Background(), core.RunOptions{}) }()

	cli.OnKeyEvent(core.KeyEvent{Key: core.KeyCtrlB})
	cli.OnKeyEvent(core.KeyEvent{Key: core.KeyCtrlB})
	cli.OnKeyEvent(core.KeyEvent{Key: core.KeyEsc})

	select {
	case err := <-done:
		assert.ErrorIs(t, err, core.ErrExit)
		assert.Contains(t, output.String(), "Invalid binary request: abc (invalid base64: illegal base64 data at input byte 0)\n")
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end after the exit key")
	}
}
