package edit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
)

func TestNewMultiMode(t *testing.T) {
	output := io.Discard
	reqHistory := NewMockHistoryRepo(t)
	cmdHistory := NewMockHistoryRepo(t)
	binHistory := NewMockHistoryRepo(t)

	multiMode := NewMultiMode(output, reqHistory, cmdHistory, binHistory)
	assert.NotNil(t, multiMode)
	assert.NotNil(t, multiMode.commandMode)
	assert.NotNil(t, multiMode.editMode)
}

func TestMultiMode_CommandMode(t *testing.T) {
	history := NewMockHistoryRepo(t)
	history.EXPECT().ResetPosition()
	history.EXPECT().AddRequest("initial")

	multiMode := &MultiMode{
		editMode:    NewEditor(io.Discard, history, true),
		commandMode: NewEditor(io.Discard, history, true),
		binaryMode:  NewEditor(io.Discard, history, true),
	}
	keyStream := make(chan core.KeyEvent, 1)

	defer close(keyStream)

	keyStream <- core.KeyEvent{Key: core.KeyEnter}

	multiMode.SetInput(keyStream)

	result, err := multiMode.CommandMode(context.Background(), "initial")
	assert.NoError(t, err)
	assert.Equal(t, "initial", result)
}

func TestMultiMode_Edit(t *testing.T) {
	history := NewMockHistoryRepo(t)
	history.EXPECT().ResetPosition()
	history.EXPECT().AddRequest("edit")

	multiMode := &MultiMode{
		commandMode: NewEditor(io.Discard, history, true),
		editMode:    NewEditor(io.Discard, history, true),
		binaryMode:  NewEditor(io.Discard, history, true),
	}

	keyStream := make(chan core.KeyEvent, 1)

	defer close(keyStream)

	keyStream <- core.KeyEvent{Key: core.KeyEnter}

	multiMode.SetInput(keyStream)

	result, err := multiMode.Edit(context.Background(), "edit")
	assert.NoError(t, err)
	assert.Equal(t, "edit", result)
}

type failingWriter struct{}

func (f failingWriter) Write(_ []byte) (n int, err error) {
	return 0, errors.New("failed to write")
}

func TestEditorOpenHook(t *testing.T) {
	tests := []struct {
		writer         io.Writer
		expectedError  error
		name           string
		expectedOutput string
	}{
		{
			name:           "Success with valid writer",
			writer:         &strings.Builder{},
			expectedOutput: "->\n\x1b[?25h", // Output contains the "->" and the ANSI escape ShowCursor
			expectedError:  nil,
		},
		{
			name:           "Error on colored write",
			writer:         failingWriter{},
			expectedOutput: "",
			expectedError:  errors.New("failed to write"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a writer for capturing output
			builder, ok := tt.writer.(*strings.Builder)

			// Execute the function
			err := editorOpenHook(tt.writer)

			// Assert expected outcomes
			assert.Equal(t, tt.expectedError, err)

			// Check writer contents for successful cases
			if ok {
				assert.Equal(t, tt.expectedOutput, builder.String())
			}
		})
	}
}

func TestEditorCloseHook(t *testing.T) {
	tests := []struct {
		writer         io.Writer
		expectedError  error
		name           string
		expectedOutput string
	}{
		{
			name:           "Success with valid writer",
			writer:         &strings.Builder{},
			expectedOutput: LineUp + LineClear + HideCursor, // Output contains the ANSI escape sequences for cursor movement and hiding
			expectedError:  nil,
		},
		{
			name:           "Error with failing writer",
			writer:         failingWriter{},
			expectedOutput: "",
			expectedError:  errors.New("failed to write"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a writer for capturing output
			builder, ok := tt.writer.(*strings.Builder)

			// Execute the function
			err := editorCloseHook(tt.writer)

			// Assert expected outcomes
			assert.Equal(t, tt.expectedError, err)

			// Check writer contents for successful cases
			if ok {
				assert.Equal(t, tt.expectedOutput, builder.String())
			}
		})
	}
}

func TestCmdEditorOpenHook(t *testing.T) {
	tests := []struct {
		writer         io.Writer
		expectedError  error
		name           string
		expectedOutput string
	}{
		{
			name:           "Success with valid writer",
			writer:         &strings.Builder{},
			expectedOutput: ":" + ShowCursor, // ':' followed by ShowCursor
			expectedError:  nil,
		},
		{
			name:           "Error with failing writer",
			writer:         failingWriter{},
			expectedOutput: "",
			expectedError:  errors.New("failed to write"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a writer for capturing output
			builder, ok := tt.writer.(*strings.Builder)

			// Execute the function
			err := cmdEditorOpenHook(tt.writer)

			// Assert expected outcomes
			assert.Equal(t, tt.expectedError, err)

			// Check writer contents for successful cases
			if ok {
				assert.Equal(t, tt.expectedOutput, builder.String())
			}
		})
	}
}

func TestCmdEditorCloseHook(t *testing.T) {
	tests := []struct {
		writer         io.Writer
		expectedError  error
		name           string
		expectedOutput string
	}{
		{
			name:           "Success with valid writer",
			writer:         &strings.Builder{},
			expectedOutput: LineClear + "\r" + HideCursor, // Verify correct output with valid writer
			expectedError:  nil,
		},
		{
			name:           "Error with failing writer",
			writer:         failingWriter{},
			expectedOutput: "",
			expectedError:  errors.New("failed to write"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a writer for capturing output
			builder, ok := tt.writer.(*strings.Builder)

			// Execute the function
			err := cmdEditorCloseHook(tt.writer)

			// Assert expected outcomes
			assert.Equal(t, tt.expectedError, err)

			// Check writer contents for successful cases
			if ok {
				assert.Equal(t, tt.expectedOutput, builder.String())
			}
		})
	}
}

func TestMultiMode_BinaryEdit(t *testing.T) {
	history := NewMockHistoryRepo(t)
	history.EXPECT().ResetPosition()
	history.EXPECT().AddRequest("bindata")

	multiMode := &MultiMode{
		commandMode: NewEditor(io.Discard, history, true),
		editMode:    NewEditor(io.Discard, history, true),
		binaryMode:  NewEditor(io.Discard, history, true),
	}

	keyStream := make(chan core.KeyEvent, 1)

	defer close(keyStream)

	keyStream <- core.KeyEvent{Key: core.KeyEnter}

	multiMode.SetInput(keyStream)

	result, err := multiMode.BinaryEdit(context.Background(), "bindata")
	assert.NoError(t, err)
	assert.Equal(t, "bindata", result)
}

func TestBinaryEditorOpenHook(t *testing.T) {
	tests := []struct {
		writer         io.Writer
		expectedError  error
		name           string
		expectedOutput string
	}{
		{
			name:           "Success with valid writer",
			writer:         &strings.Builder{},
			expectedOutput: "0101 ->\n" + ShowCursor,
			expectedError:  nil,
		},
		{
			name:           "Error on colored write",
			writer:         failingWriter{},
			expectedOutput: "",
			expectedError:  errors.New("failed to write"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder, ok := tt.writer.(*strings.Builder)

			err := binaryEditorOpenHook(tt.writer)

			assert.Equal(t, tt.expectedError, err)

			if ok {
				assert.Equal(t, tt.expectedOutput, builder.String())
			}
		})
	}
}

func TestBinaryEditorCloseHook(t *testing.T) {
	tests := []struct {
		writer         io.Writer
		expectedError  error
		name           string
		expectedOutput string
	}{
		{
			name:           "Success with valid writer",
			writer:         &strings.Builder{},
			expectedOutput: LineUp + LineClear + HideCursor,
			expectedError:  nil,
		},
		{
			name:           "Error with failing writer",
			writer:         failingWriter{},
			expectedOutput: "",
			expectedError:  errors.New("failed to write"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder, ok := tt.writer.(*strings.Builder)

			err := binaryEditorCloseHook(tt.writer)

			assert.Equal(t, tt.expectedError, err)

			if ok {
				assert.Equal(t, tt.expectedOutput, builder.String())
			}
		})
	}
}

func TestMultiMode_EditorsEscapeControlCharacters(t *testing.T) {
	const raw = "a\x1b[2J\u009bb"

	editors := []struct {
		edit func(m *MultiMode, ctx context.Context, initBuffer string) (string, error)
		name string
	}{
		{name: "request", edit: (*MultiMode).Edit},
		{name: "command", edit: (*MultiMode).CommandMode},
		{name: "binary", edit: (*MultiMode).BinaryEdit},
	}

	for _, tt := range editors {
		for _, isFromHistory := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/from history %t", tt.name, isFromHistory), func(t *testing.T) {
				history := NewMockHistoryRepo(t)
				history.EXPECT().ResetPosition()
				history.EXPECT().AddRequest(raw)

				keyStream := make(chan core.KeyEvent, 2)
				initial := raw

				if isFromHistory {
					history.EXPECT().PrevRequest().Return(raw)

					initial = ""

					keyStream <- core.KeyEvent{Key: core.KeyArrowUp}
				}

				keyStream <- core.KeyEvent{Key: core.KeyCtrlS}

				output := new(bytes.Buffer)
				multiMode := NewMultiMode(output, history, history, history)
				multiMode.SetInput(keyStream)

				result, err := tt.edit(multiMode, context.Background(), initial)
				assert.NoError(t, err)
				assert.Equal(t, raw, result)
				assert.Contains(t, output.String(), `a\u001b[2J\u009bb`)
				assert.NotContains(t, output.String(), "\x1b[2J")
				assert.NotContains(t, output.String(), "\u009b")
			})
		}
	}
}
