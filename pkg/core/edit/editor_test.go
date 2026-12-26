package edit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/repo/history"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestNewEditor(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)
	editor := NewEditor(output, mockHistory, false)

	if editor.content == nil {
		t.Error("Expected non-nil content")
	}

	if editor.output != output {
		t.Error("Expected output to be set")
	}

	if editor.history != mockHistory {
		t.Error("Expected history to be set")
	}
}

func TestEdit(t *testing.T) {
	output := new(bytes.Buffer)

	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()
	mockHistory.EXPECT().AddRequest("request")

	editor := NewEditor(output, mockHistory, false)

	keyStream := make(chan core.KeyEvent)
	defer close(keyStream)

	editor.SetInput(keyStream)

	go func() {
		for _, key := range "request" {
			keyStream <- core.KeyEvent{Rune: key}
		}

		keyStream <- core.KeyEvent{Key: core.KeyCtrlS}
	}()

	req, err := editor.Edit(context.Background(), "")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if req != "request" {
		t.Errorf("Expected empty request, got %s", req)
	}
}

func TestEditor_Edit_FailOpenHook(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)

	editor := NewEditor(io.Discard, mockHistory, false, WithOpenHook(func(_ io.Writer) error {
		return assert.AnError
	}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	req, err := editor.Edit(ctx, "")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, req)
}

func TestEditor_Edit_FailCloseHook(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(io.Discard, mockHistory, true, WithCloseHook(func(_ io.Writer) error {
		return assert.AnError
	}))

	keyStream := make(chan core.KeyEvent, 1)
	defer close(keyStream)

	editor.SetInput(keyStream)

	go func() {
		keyStream <- core.KeyEvent{Key: core.KeyEnter}
	}()

	req, err := editor.Edit(context.Background(), "")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, req)
}

func TestEditInterrupted(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(io.Discard, mockHistory, false)

	keyStream := make(chan core.KeyEvent)
	defer close(keyStream)

	editor.SetInput(keyStream)

	go func() {
		keyStream <- core.KeyEvent{Key: core.KeyCtrlC}
	}()

	req, err := editor.Edit(context.Background(), "")
	if err == nil {
		t.Error("Expected error")
	}

	if req != "" {
		t.Errorf("Expected empty request, got %s", req)
	}

	go func() {
		keyStream <- core.KeyEvent{Key: core.KeyCtrlD}
	}()

	req, err = editor.Edit(context.Background(), "")

	if !errors.Is(err, core.ErrInterrupted) {
		t.Error("Expected error")
	}

	if req != "" {
		t.Errorf("Expected empty request, got %s", req)
	}
}

func TestEdit_CancelledContext(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(io.Discard, mockHistory, false)

	keyStream := make(chan core.KeyEvent)
	defer close(keyStream)

	editor.SetInput(keyStream)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	req, err := editor.Edit(ctx, "")

	if !errors.Is(err, core.ErrInterrupted) {
		t.Error("Expected error")
	}

	if req != "" {
		t.Errorf("Expected empty request, got %s", req)
	}
}

func TestEdit_InterruptClearsText(t *testing.T) {
	const (
		clearRow     = LineClear + ReturnCarriage
		clearPrevRow = LineUp + clearRow
	)

	interrupts := []struct {
		interrupt func(keys chan core.KeyEvent, cancel context.CancelFunc)
		name      string
		wantErr   string
	}{
		{
			name:      "Ctrl+C",
			interrupt: func(keys chan core.KeyEvent, _ context.CancelFunc) { keys <- core.KeyEvent{Key: core.KeyCtrlC} },
			wantErr:   "failed to handle key event: interrupted",
		},
		{
			name:      "Ctrl+D",
			interrupt: func(keys chan core.KeyEvent, _ context.CancelFunc) { keys <- core.KeyEvent{Key: core.KeyCtrlD} },
			wantErr:   "failed to handle key event: interrupted",
		},
		{
			name:      "cancelled context",
			interrupt: func(_ chan core.KeyEvent, cancel context.CancelFunc) { cancel() },
			wantErr:   "interrupted",
		},
		{
			name:      "closed keyboard",
			interrupt: func(keys chan core.KeyEvent, _ context.CancelFunc) { close(keys) },
			wantErr:   "keyboard stream was unexpectedly closed",
		},
	}

	tests := []struct {
		name string
		text string
		want string
		keys []core.Key
	}{
		{name: "no text", want: ""},
		{name: "one line", text: "draft", want: "draft" + clearRow},
		{
			name: "two lines with the cursor in the first",
			text: "a\nb",
			keys: []core.Key{core.KeyArrowLeft, core.KeyArrowLeft},
			// The arrows move the cursor to the end of the first line. Clearing starts from the end of the text.
			want: "a\nb" + Backspace + LineUp + "a" + "\nb" + clearRow + clearPrevRow,
		},
	}

	for _, tt := range tests {
		for _, in := range interrupts {
			t.Run(tt.name+"/"+in.name, func(t *testing.T) {
				mockHistory := NewMockHistoryRepo(t)
				mockHistory.EXPECT().ResetPosition()

				output := new(bytes.Buffer)
				editor := NewEditor(output, mockHistory, false, WithCloseHook(func(w io.Writer) error {
					_, err := io.WriteString(w, "closed")
					return err
				}))

				// Unbuffered, so the editor has taken all the keys when the interrupt comes.
				keys := make(chan core.KeyEvent)
				editor.SetInput(keys)

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				go func() {
					for _, key := range tt.keys {
						keys <- core.KeyEvent{Key: key}
					}

					in.interrupt(keys, cancel)
				}()

				req, err := editor.Edit(ctx, tt.text)

				assert.EqualError(t, err, in.wantErr)
				assert.Empty(t, req)
				assert.Equal(t, tt.want+"closed", output.String())
			})
		}
	}
}

func TestEdit_NoInput(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(io.Discard, mockHistory, false)

	req, err := editor.Edit(context.Background(), "")

	assert.EqualError(t, err, "input stream is not set")
	assert.Empty(t, req)
}

func TestEditExitEditor(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(io.Discard, mockHistory, false)

	keyStream := make(chan core.KeyEvent)
	defer close(keyStream)

	editor.SetInput(keyStream)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	req, err := editor.Edit(ctx, "")

	assert.ErrorIs(t, err, core.ErrInterrupted)
	assert.Empty(t, req)
}

func TestEditClosingKeyboard(t *testing.T) {
	output := new(bytes.Buffer)

	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(output, mockHistory, false)

	keyStream := make(chan core.KeyEvent)
	close(keyStream)

	editor.SetInput(keyStream)

	req, err := editor.Edit(context.Background(), "")
	if err == nil {
		t.Error("Expected error")
	}

	if req != "" {
		t.Errorf("Expected empty request, got %s", req)
	}
}

func TestEditSpecialKeys(t *testing.T) {
	output := new(bytes.Buffer)

	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().ResetPosition()

	editor := NewEditor(output, mockHistory, false)

	keyStream := make(chan core.KeyEvent)
	defer close(keyStream)

	editor.SetInput(keyStream)

	go func() {
		for _, key := range []core.Key{
			core.KeySpace,
			core.KeyCtrlU,
			core.KeyEsc,
		} {
			keyStream <- core.KeyEvent{Key: key}
		}
	}()

	req, err := editor.Edit(context.Background(), "")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if req != "" {
		t.Errorf("Expected empty request, got %s", req)
	}

	outputStr := output.String()

	if outputStr != " "+LineClear+"\r" {
		t.Errorf("Unexpected output: %q", outputStr)
	}
}
func TestHandleEscKey(t *testing.T) {
	tests := []struct {
		name     string
		expected string
		keyEvent core.KeyEvent
		handled  bool
	}{
		{
			name:     "Alt + Left",
			keyEvent: core.KeyEvent{Rune: 98},
			expected: "",
			handled:  true,
		},
		{
			name:     "Alt + Right",
			keyEvent: core.KeyEvent{Rune: 102},
			expected: "",
			handled:  true,
		},
		{
			name:     "Alt + Delete",
			keyEvent: core.KeyEvent{Rune: 100},
			expected: "",
			handled:  true,
		},
		{
			name:     "Esc",
			keyEvent: core.KeyEvent{Rune: 0},
			expected: "",
			handled:  false,
		},
		{
			name:     "Esc + any other key",
			keyEvent: core.KeyEvent{Rune: 1},
			expected: "",
			handled:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			editor := NewEditor(output, nil, false)

			handled := handleEscKey(tt.keyEvent, editor)

			assert.Equal(t, tt.handled, handled, "Expected handled to be %v, got %v", tt.handled, handled)

			outputStr := output.String()
			if tt.expected != "" {
				assert.Contains(t, outputStr, tt.expected, "Expected output to contain %q", tt.expected)
			}
		})
	}
}

func TestNewLineOrDone(t *testing.T) {
	tests := []struct {
		name           string
		expectedOutput string
		prevSymbol     rune
		isSingleLine   bool
		isPasting      bool
		expectedIsDone bool
	}{
		{
			name:           "Single line editor",
			isSingleLine:   true,
			prevSymbol:     'a',
			isPasting:      false,
			expectedIsDone: true,
			expectedOutput: "",
		},
		{
			name:           "Multi-line, previous is backslash",
			isSingleLine:   false,
			prevSymbol:     '\\',
			isPasting:      false,
			expectedIsDone: false,
			expectedOutput: "\b \b\n",
		},
		{
			name:           "Multi-line, previous is backslash, pasting",
			isSingleLine:   false,
			prevSymbol:     '\\',
			isPasting:      true,
			expectedIsDone: false,
			expectedOutput: "\n",
		},
		{
			name:           "Multi-line, no backslash, not pasting",
			isSingleLine:   false,
			prevSymbol:     'a',
			isPasting:      false,
			expectedIsDone: true,
			expectedOutput: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			content := NewContent()
			content.InsertSymbol(tt.prevSymbol)

			editor := &Editor{
				output:       output,
				content:      content,
				isSingleLine: tt.isSingleLine,
			}

			isDone := editor.newLineOrDone(tt.isPasting)

			assert.Equal(t, tt.expectedIsDone, isDone)
			assert.Equal(t, tt.expectedOutput, output.String())
		})
	}
}

func TestEditorHandleKey_LineFeed(t *testing.T) {
	const (
		pasted = 0
		soon   = 10 * time.Millisecond
		typed  = time.Second
	)

	type press struct {
		key core.KeyEvent
		gap time.Duration
	}

	char := func(r rune, gap time.Duration) press { return press{key: core.KeyEvent{Rune: r}, gap: gap} }
	lineFeed := func(gap time.Duration) press { return press{key: core.KeyEvent{Key: core.KeyCtrlJ}, gap: gap} }
	enter := func(gap time.Duration) press { return press{key: core.KeyEvent{Key: core.KeyEnter}, gap: gap} }
	left := press{key: core.KeyEvent{Key: core.KeyArrowLeft}, gap: typed}

	tests := []struct {
		name         string
		want         string
		keys         []press
		isSingleLine bool
	}{
		{name: "pasted", keys: []press{char('a', pasted), lineFeed(pasted), char('b', pasted)}, want: "a\nb"},
		{name: "typed", keys: []press{char('a', typed), lineFeed(typed), char('b', typed)}, want: "a\nb"},
		{name: "at the cursor", keys: []press{char('a', typed), char('b', typed), left, lineFeed(typed)}, want: "a\nb"},
		{name: "after a backslash", keys: []press{char('\\', typed), lineFeed(typed)}, want: "\\\n"},
		{name: "two in a row", keys: []press{char('a', pasted), lineFeed(pasted), lineFeed(pasted), char('b', pasted)}, want: "a\n\nb"},
		{name: "Windows line ending", keys: []press{char('a', pasted), enter(pasted), lineFeed(pasted), char('b', pasted)}, want: "a\nb"},
		{name: "Windows line ending in two parts", keys: []press{char('a', pasted), enter(pasted), lineFeed(soon), char('b', pasted)}, want: "a\nb"},
		{
			name: "two Windows line endings",
			keys: []press{char('a', pasted), enter(pasted), lineFeed(pasted), enter(pasted), lineFeed(pasted), char('b', pasted)},
			want: "a\n\nb",
		},
		{
			name: "after a Windows line ending",
			keys: []press{char('a', pasted), enter(pasted), lineFeed(pasted), lineFeed(pasted), char('b', pasted)},
			want: "a\n\nb",
		},
		{name: "typed after a pasted carriage return", keys: []press{char('a', pasted), enter(pasted), lineFeed(typed)}, want: "a\n\n"},
		{name: "typed after a backslash and Enter", keys: []press{char('\\', typed), enter(typed), lineFeed(typed)}, want: "\n\n"},
		{name: "pasted in a single line", keys: []press{char('a', pasted), lineFeed(pasted), char('b', pasted)}, want: "ab", isSingleLine: true},
		{name: "typed in a single line", keys: []press{char('a', typed), lineFeed(typed), char('b', typed)}, want: "ab", isSingleLine: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			editor := NewEditor(io.Discard, NewMockHistoryRepo(t), tt.isSingleLine)

			for _, p := range tt.keys {
				editor.prevPressedTime = time.Now().Add(-p.gap)

				// A pasted key must count as one on a busy machine too.
				if p.gap == pasted {
					editor.prevPressedTime = time.Now().Add(time.Minute)
				}

				next, res, err := editor.handleKey(p.key)

				assert.NoError(t, err)
				assert.True(t, next)
				assert.Empty(t, res)
			}

			assert.Equal(t, tt.want, editor.content.String())
		})
	}
}

func TestEditorHandleKey(t *testing.T) {
	tests := []struct {
		expectedErr    error
		name           string
		expectedRes    string
		expectedOutput string
		keyEvent       core.KeyEvent
		expectedNext   bool
	}{
		{
			name:         "Empty Event",
			keyEvent:     core.KeyEvent{},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Ctrl+S for Done",
			keyEvent:     core.KeyEvent{Key: core.KeyCtrlS},
			expectedNext: false,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Ctrl+C Interrupt",
			keyEvent:     core.KeyEvent{Key: core.KeyCtrlC},
			expectedNext: false,
			expectedRes:  "",
			expectedErr:  core.ErrInterrupted,
		},
		{
			name:         "Ctrl+D Interrupt",
			keyEvent:     core.KeyEvent{Key: core.KeyCtrlD},
			expectedNext: false,
			expectedRes:  "",
			expectedErr:  core.ErrInterrupted,
		},
		{
			name:         "Alt+Backspace",
			keyEvent:     core.KeyEvent{Key: core.KeyAltBackspace},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:           "Space Key",
			keyEvent:       core.KeyEvent{Key: core.KeySpace},
			expectedNext:   true,
			expectedRes:    "",
			expectedErr:    nil,
			expectedOutput: " ",
		},
		{
			name:         "Backspace Key",
			keyEvent:     core.KeyEvent{Key: core.KeyBackspace},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Delete Key",
			keyEvent:     core.KeyEvent{Key: core.KeyDelete},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Arrow Left Key",
			keyEvent:     core.KeyEvent{Key: core.KeyArrowLeft},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Arrow Right Key",
			keyEvent:     core.KeyEvent{Key: core.KeyArrowRight},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Tab with No Dictionary",
			keyEvent:     core.KeyEvent{Key: core.KeyTab},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Home Key",
			keyEvent:     core.KeyEvent{Key: core.KeyHome},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "End Key",
			keyEvent:     core.KeyEvent{Key: core.KeyEnd},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Arrow Up Key",
			keyEvent:     core.KeyEvent{Key: core.KeyArrowUp},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Arrow Down Key",
			keyEvent:     core.KeyEvent{Key: core.KeyArrowDown},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Esc Key",
			keyEvent:     core.KeyEvent{Key: core.KeyEsc},
			expectedNext: false,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Alt + Left Key",
			keyEvent:     core.KeyEvent{Key: core.KeyEsc, Rune: 98},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
		{
			name:         "Ctrl + L",
			keyEvent:     core.KeyEvent{Key: core.KeyCtrlL},
			expectedNext: true,
			expectedRes:  "",
			expectedErr:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			editor := NewEditor(output, nil, false)

			mockHistory := NewMockHistoryRepo(t)
			mockHistory.EXPECT().PrevRequest().Return("").Maybe()
			mockHistory.EXPECT().NextRequest().Return("").Maybe()
			mockHistory.EXPECT().Search(mock.Anything).Return("").Maybe()

			editor.history = mockHistory

			next, res, err := editor.handleKey(tt.keyEvent)

			assert.Equal(t, tt.expectedNext, next, "Expected next to be %v, got %v", tt.expectedNext, next)
			assert.Equal(t, tt.expectedRes, res, "Expected res to be %q, got %q", tt.expectedRes, res)

			if tt.expectedErr != nil {
				assert.ErrorIs(t, err, tt.expectedErr, "Expected error %v, got %v", tt.expectedErr, err)
			} else {
				assert.NoError(t, err, "Expected no error, got %v", err)
			}

			if tt.expectedOutput != "" {
				assert.Contains(t, output.String(), tt.expectedOutput, "Expected output to contain %q", tt.expectedOutput)
			}
		})
	}
}

func TestEditor_prevFromHistory(t *testing.T) {
	tests := []struct {
		name           string
		mockHistory    func(*MockHistoryRepo)
		initialBuffer  string
		expectedOutput string
	}{
		{
			name: "No history available (empty request)",
			mockHistory: func(mockHistory *MockHistoryRepo) {
				mockHistory.EXPECT().PrevRequest().Return("")
			},
			initialBuffer:  "",
			expectedOutput: Bell,
		},
		{
			name: "History available",
			mockHistory: func(mockHistory *MockHistoryRepo) {
				mockHistory.EXPECT().PrevRequest().Return("previous request")
			},
			initialBuffer:  "",
			expectedOutput: "previous request",
		},
		{
			name: "Buffer already present, history overrides",
			mockHistory: func(mockHistory *MockHistoryRepo) {
				mockHistory.EXPECT().PrevRequest().Return("new request")
			},
			initialBuffer:  "current buffer",
			expectedOutput: "\x1b[2K\rnew request",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockHistory := NewMockHistoryRepo(t)
			tt.mockHistory(mockHistory)

			output := new(bytes.Buffer)
			content := NewContent()
			content.ReplaceText(tt.initialBuffer)

			editor := &Editor{
				history: mockHistory,
				output:  output,
				content: content,
			}

			editor.prevFromHistory()

			assert.Equal(t, tt.expectedOutput, output.String())
		})
	}
}

func TestEditor_nextFromHistory(t *testing.T) {
	tests := []struct {
		name           string
		mockHistory    func(*MockHistoryRepo)
		editBuffer     string
		expectedOutput string
	}{
		{
			name: "No history available (empty request)",
			mockHistory: func(mockHistory *MockHistoryRepo) {
				mockHistory.EXPECT().NextRequest().Return("")
			},
			expectedOutput: Bell,
		},
		{
			name: "History available",
			mockHistory: func(mockHistory *MockHistoryRepo) {
				mockHistory.EXPECT().NextRequest().Return("next request")
			},
			expectedOutput: "next request",
		},
		{
			name: "No history available but buffer exists",
			mockHistory: func(mockHistory *MockHistoryRepo) {
				mockHistory.EXPECT().NextRequest().Return("")
			},
			editBuffer:     "edited buffer",
			expectedOutput: "edited buffer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockHistory := NewMockHistoryRepo(t)
			tt.mockHistory(mockHistory)

			output := new(bytes.Buffer)
			content := NewContent()

			editor := &Editor{
				history: mockHistory,
				output:  output,
				content: content,
			}

			if tt.editBuffer != "" {
				buf := tt.editBuffer
				editor.buffer = &buf
			}

			editor.nextFromHistory()

			assert.Equal(t, tt.expectedOutput, output.String())
		})
	}
}

func TestEditor_HandleFuzzySearch_WithSelection(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)
	editor := NewEditor(output, mockHistory, false)

	// Set context for handleFuzzySearch
	editor.ctx = context.Background()

	// Mock FuzzySearch to return some matches
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{
		{Request: "first match", Score: 100},
		{Request: "second match", Score: 90},
	})

	// Set initial content
	editor.content.InsertSymbol('a')
	initialContent := editor.content.String()

	// Create picker and set input
	input := make(chan core.KeyEvent, 2)
	input <- core.KeyEvent{Key: core.KeyEnter} // Select first match

	editor.SetInput(input)

	next, res, err := editor.handleFuzzySearch()

	assert.True(t, next)
	assert.Empty(t, res)
	assert.NoError(t, err)
	// Content should be replaced with selection
	assert.NotEqual(t, initialContent, editor.content.String())
	assert.Contains(t, editor.content.String(), "first match")
}

func TestEditor_HandleFuzzySearch_Canceled(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)
	editor := NewEditor(output, mockHistory, false)

	// Set context for handleFuzzySearch
	editor.ctx = context.Background()

	// Mock FuzzySearch
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	// Set initial content
	editor.content.InsertSymbol('a')
	editor.content.InsertSymbol('b')
	initialContent := editor.content.String()

	// Create picker and set input - user presses Escape
	input := make(chan core.KeyEvent, 1)
	input <- core.KeyEvent{Key: core.KeyEsc}

	editor.SetInput(input)

	next, res, err := editor.handleFuzzySearch()

	assert.True(t, next)
	assert.Empty(t, res)
	assert.NoError(t, err)
	// Content should be restored
	assert.Equal(t, initialContent, editor.content.String())
}

func TestEditor_HandleFuzzySearch_NoSelection(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)
	editor := NewEditor(output, mockHistory, false)

	// Set context for handleFuzzySearch
	editor.ctx = context.Background()

	// Mock FuzzySearch to return no matches
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	// Set initial content
	editor.content.InsertSymbol('a')
	editor.content.InsertSymbol('b')
	initialContent := editor.content.String()

	// Create picker and set input - press Enter with no matches
	input := make(chan core.KeyEvent, 1)
	input <- core.KeyEvent{Key: core.KeyEnter}

	editor.SetInput(input)

	next, res, err := editor.handleFuzzySearch()

	assert.True(t, next)
	assert.Empty(t, res)
	assert.NoError(t, err)
	// Content should be restored since no selection was made
	assert.Equal(t, initialContent, editor.content.String())
}

func TestEditor_HandleFuzzySearch_ContextCancellation(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)
	editor := NewEditor(output, mockHistory, false)

	// Create a cancellable context
	ctx, cancel := context.WithCancel(context.Background())
	editor.ctx = ctx

	// Mock FuzzySearch
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{
		{Request: "first match", Score: 100},
	})

	// Create input channel but don't send anything - picker will wait
	input := make(chan core.KeyEvent, 1)
	editor.SetInput(input)

	// Cancel context before picker can process
	cancel()

	// handleFuzzySearch should respect the cancelled context
	next, res, err := editor.handleFuzzySearch()

	// Picker should return with ErrInterrupted due to context cancellation
	assert.True(t, next)
	assert.Empty(t, res)
	assert.NoError(t, err) // handleFuzzySearch handles ErrInterrupted internally
}

func TestEditor_HandleTabCompletion(t *testing.T) {
	tests := []struct {
		name           string
		currentWord    string
		searchResult   string
		expectedOutput string
	}{
		{
			name:           "No match found",
			currentWord:    "test",
			searchResult:   "",
			expectedOutput: "",
		},
		{
			name:           "Match equals current word",
			currentWord:    "test",
			searchResult:   "test",
			expectedOutput: "",
		},
		{
			name:           "Match with control characters",
			currentWord:    "tes",
			searchResult:   "test\x1b[2J",
			expectedOutput: `t\u001b[2J`,
		},
		{
			name:           "Match found with completion",
			currentWord:    "tes",
			searchResult:   "test",
			expectedOutput: "t",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			mockHistory := NewMockHistoryRepo(t)
			mockHistory.EXPECT().Search(tt.currentWord).Return(tt.searchResult)

			content := NewContent()
			editor := &Editor{
				history: mockHistory,
				output:  output,
				content: content,
			}

			// Set up content with current word
			for _, r := range tt.currentWord {
				content.InsertSymbol(r)
			}

			next, res, err := editor.handleTabCompletion()

			assert.True(t, next)
			assert.Empty(t, res)
			assert.NoError(t, err)

			if tt.expectedOutput != "" {
				assert.Contains(t, output.String(), tt.expectedOutput)
			}
		})
	}
}

func TestEditor_HandleClearScreen(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)

	onOpenCalled := false
	editor := NewEditor(output, mockHistory, false, WithOpenHook(func(_ io.Writer) error {
		onOpenCalled = true
		return nil
	}))

	content := editor.content
	content.InsertSymbol('t')
	content.InsertSymbol('e')
	content.InsertSymbol('s')
	content.InsertSymbol('t')

	next, res, err := editor.handleClearScreen()

	assert.True(t, next)
	assert.Empty(t, res)
	assert.NoError(t, err)
	assert.True(t, onOpenCalled, "Expected onOpen hook to be called")
	assert.Contains(t, output.String(), core.ClearTerminal)
}

func TestEditor_HandleClearScreen_ErrorOnClear(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	writer := failingWriter{}

	editor := NewEditor(writer, mockHistory, false)

	next, res, err := editor.handleClearScreen()

	assert.False(t, next)
	assert.Empty(t, res)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to clear terminal")
}

func TestEditor_HandleClearScreen_ErrorOnOpen(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := NewMockHistoryRepo(t)

	expectedErr := errors.New("open hook error")
	editor := NewEditor(output, mockHistory, false, WithOpenHook(func(_ io.Writer) error {
		return expectedErr
	}))

	next, res, err := editor.handleClearScreen()

	assert.False(t, next)
	assert.Empty(t, res)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to execute open hook")
}
