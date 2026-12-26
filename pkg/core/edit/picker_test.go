package edit

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/repo/history"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNewFuzzyPicker(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	picker := NewFuzzyPicker(output, mockHistory)

	assert.NotNil(t, picker)
	assert.Equal(t, output, picker.output)
	assert.Equal(t, mockHistory, picker.history)
}

func TestFuzzyPicker_SetInput(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	picker := NewFuzzyPicker(output, mockHistory)

	input := make(chan core.KeyEvent)
	picker.SetInput(input)

	// Test that input was set (we can't directly compare channels due to type conversion)
	assert.NotNil(t, picker.input)
}

func TestFuzzyPicker_Pick_NoInput(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	picker := NewFuzzyPicker(output, mockHistory)

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.Error(t, err)
	assert.Empty(t, result)
	assert.Contains(t, err.Error(), "input stream is not set")
}

func TestFuzzyPicker_Pick_ContextCanceled(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent)
	picker.SetInput(input)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	result, err := picker.Pick(ctx)

	assert.ErrorIs(t, err, core.ErrInterrupted)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_Escape(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 1)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: core.KeyEsc}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.ErrorIs(t, err, core.ErrInterrupted)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_IgnoresAltShortcut(t *testing.T) {
	mockHistory := NewMockHistoryRepo(t)
	mockHistory.EXPECT().FuzzySearch("").Return([]history.FuzzyMatch{{Request: "hi", Score: 100}})

	picker := NewFuzzyPicker(new(bytes.Buffer), mockHistory)
	input := make(chan core.KeyEvent, 2)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: core.KeyEsc, Rune: 'b'}

	input <- core.KeyEvent{Key: core.KeyEnter}

	result, err := picker.Pick(t.Context())

	assert.NoError(t, err)
	assert.Equal(t, "hi", result)
}

func TestFuzzyPicker_Pick_EnterWithSelection(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	matches := []history.FuzzyMatch{
		{Request: "test request 1", Score: 100},
		{Request: "test request 2", Score: 90},
	}

	mockHistory.On("FuzzySearch", "").Return(matches)

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 1)
	picker.SetInput(input)

	// Send Enter key to select the first match
	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "test request 1", result)
}

func TestFuzzyPicker_Pick_UTF8Backspace(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "你").Return([]history.FuzzyMatch{
		{Request: "你好世界", Score: 100},
	})
	mockHistory.On("FuzzySearch", "你好").Return([]history.FuzzyMatch{
		{Request: "你好世界", Score: 100},
	})
	mockHistory.On("FuzzySearch", "你好🎉").Return([]history.FuzzyMatch{
		{Request: "你好世界🎉", Score: 100},
	})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 10) // Increased buffer size
	picker.SetInput(input)

	// Type Chinese characters
	input <- core.KeyEvent{Key: 0, Rune: '你'}

	input <- core.KeyEvent{Key: 0, Rune: '好'}

	// Type emoji
	input <- core.KeyEvent{Key: 0, Rune: '🎉'}

	// Backspace should remove emoji (multi-byte character)
	input <- core.KeyEvent{Key: core.KeyBackspace}

	// Backspace should remove '好'
	input <- core.KeyEvent{Key: core.KeyBackspace}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "你好世界", result)
	mockHistory.AssertCalled(t, "FuzzySearch", "你")
	mockHistory.AssertCalled(t, "FuzzySearch", "你好")
	mockHistory.AssertCalled(t, "FuzzySearch", "你好🎉")
}

func TestFuzzyPicker_FormatMatchLine_UTF8Truncation(t *testing.T) {
	tests := []struct {
		name       string
		request    string
		isSelected bool
		maxLen     int
	}{
		{
			name:       "ASCII string under limit",
			request:    "short",
			isSelected: false,
			maxLen:     100,
		},
		{
			name:       "Long ASCII string",
			request:    strings.Repeat("a", 150),
			isSelected: false,
			maxLen:     100,
		},
		{
			name:       "UTF-8 Chinese characters",
			request:    strings.Repeat("你好", 60), // Each character is 3 bytes
			isSelected: true,
			maxLen:     100,
		},
		{
			name:       "UTF-8 emoji",
			request:    strings.Repeat("🎉", 60), // Each emoji is 4 bytes
			isSelected: false,
			maxLen:     100,
		},
		{
			name:       "Mixed ASCII and UTF-8",
			request:    strings.Repeat("Hello你好🎉", 15),
			isSelected: true,
			maxLen:     100,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match := history.FuzzyMatch{Request: tt.request}
			result := formatMatchLine(match, tt.isSelected, math.MaxInt)

			// Should not panic on multi-byte characters
			assert.NotEmpty(t, result)

			// Remove ANSI codes for length checking
			cleaned := strings.ReplaceAll(result, "\033[7m", "")
			cleaned = strings.ReplaceAll(cleaned, "\033[0m", "")
			cleaned = strings.TrimPrefix(cleaned, "> ")
			cleaned = strings.TrimPrefix(cleaned, "  ")

			// Check that result is properly truncated (in runes, not bytes)
			if len([]rune(tt.request)) > tt.maxLen {
				assert.Contains(t, cleaned, "...")
				// Verify truncation doesn't break UTF-8 encoding
				assert.True(t, len([]rune(cleaned)) <= tt.maxLen+3) // +3 for "..."
			}
		})
	}
}

func TestFuzzyPicker_Pick_UTF8CharInput(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "П").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "Пр").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "При").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "Прив").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "Приве").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "Привет").Return([]history.FuzzyMatch{
		{Request: "Привет мир", Score: 100},
	})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 10) // Increased buffer size
	picker.SetInput(input)

	// Type Russian characters (Cyrillic)
	for _, r := range "Привет" {
		input <- core.KeyEvent{Key: 0, Rune: r}
	}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "Привет мир", result)
	mockHistory.AssertCalled(t, "FuzzySearch", "Привет")
}

func TestFuzzyPicker_Pick_EnterWithNoMatches(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 1)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_CharInput(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	// Initial render with empty query
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	// After typing 't'
	matches := []history.FuzzyMatch{
		{Request: "test", Score: 100},
	}
	mockHistory.On("FuzzySearch", "t").Return(matches)

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 2)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: 0, Rune: 't'}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "test", result)
}

func TestFuzzyPicker_Pick_ArrowNavigation(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	matches := []history.FuzzyMatch{
		{Request: "first", Score: 100},
		{Request: "second", Score: 90},
		{Request: "third", Score: 80},
	}

	mockHistory.On("FuzzySearch", "").Return(matches)

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 3)
	picker.SetInput(input)

	// Navigate down twice, then select
	input <- core.KeyEvent{Key: core.KeyArrowDown}

	input <- core.KeyEvent{Key: core.KeyArrowDown}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "third", result)
}

func TestFuzzyPicker_Pick_ArrowUp(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	matches := []history.FuzzyMatch{
		{Request: "first", Score: 100},
		{Request: "second", Score: 90},
	}

	mockHistory.On("FuzzySearch", "").Return(matches)

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 4)
	picker.SetInput(input)

	// Navigate down, then up, then select
	input <- core.KeyEvent{Key: core.KeyArrowDown}

	input <- core.KeyEvent{Key: core.KeyArrowUp}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "first", result)
}

func TestFuzzyPicker_Pick_Backspace(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "t").Return([]history.FuzzyMatch{
		{Request: "test", Score: 100},
	})
	mockHistory.On("FuzzySearch", "te").Return([]history.FuzzyMatch{
		{Request: "test", Score: 100},
	})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 4)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: 0, Rune: 't'}

	input <- core.KeyEvent{Key: 0, Rune: 'e'}

	input <- core.KeyEvent{Key: core.KeyBackspace}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "test", result)
}

func TestFuzzyPicker_Pick_CtrlU(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "t").Return([]history.FuzzyMatch{
		{Request: "test", Score: 100},
	})
	mockHistory.On("FuzzySearch", "te").Return([]history.FuzzyMatch{
		{Request: "test", Score: 100},
	})
	mockHistory.On("FuzzySearch", "tes").Return([]history.FuzzyMatch{
		{Request: "test", Score: 100},
	})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 5)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: 0, Rune: 't'}

	input <- core.KeyEvent{Key: 0, Rune: 'e'}

	input <- core.KeyEvent{Key: 0, Rune: 's'}

	input <- core.KeyEvent{Key: core.KeyCtrlU}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Empty(t, result)
}

func TestFuzzyPicker_FormatMatchLine(t *testing.T) {
	tests := []struct {
		name       string
		expected   string
		match      history.FuzzyMatch
		isSelected bool
	}{
		{
			name:       "Not selected",
			match:      history.FuzzyMatch{Request: "test request"},
			isSelected: false,
			expected:   "  test request",
		},
		{
			name:       "Selected",
			match:      history.FuzzyMatch{Request: "test request"},
			isSelected: true,
			expected:   "\033[7m> test request\033[0m",
		},
		{
			name:       "Long line truncated",
			match:      history.FuzzyMatch{Request: strings.Repeat("a", 150)},
			isSelected: false,
			expected:   "...",
		},
		{
			name:       "Multiline replaced with spaces",
			match:      history.FuzzyMatch{Request: "line1\nline2\nline3"},
			isSelected: false,
			expected:   "  line1 line2 line3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatMatchLine(tt.match, tt.isSelected, math.MaxInt)
			assert.Contains(t, result, tt.expected)
		})
	}
}

func TestFuzzyPicker_Pick_InputStreamClosed(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent)
	picker.SetInput(input)

	close(input) // Close the channel immediately

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.Error(t, err)
	assert.Empty(t, result)
	assert.Contains(t, err.Error(), "keyboard stream was unexpectedly closed")
}

func TestFuzzyPicker_Pick_CtrlC(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 1)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: core.KeyCtrlC}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.ErrorIs(t, err, core.ErrInterrupted)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_CtrlD(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 1)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: core.KeyCtrlD}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.ErrorIs(t, err, core.ErrInterrupted)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_ClearsScreen(t *testing.T) {
	press := func(key core.Key) func(chan core.KeyEvent, context.CancelFunc) {
		return func(keys chan core.KeyEvent, _ context.CancelFunc) { keys <- core.KeyEvent{Key: key} }
	}

	tests := []struct {
		end     func(keys chan core.KeyEvent, cancel context.CancelFunc)
		name    string
		wantErr string
	}{
		{name: "Enter", end: press(core.KeyEnter)},
		{name: "Esc", end: press(core.KeyEsc), wantErr: "interrupted"},
		{name: "Ctrl+C", end: press(core.KeyCtrlC), wantErr: "interrupted"},
		{name: "Ctrl+D", end: press(core.KeyCtrlD), wantErr: "interrupted"},
		{
			name:    "cancelled context",
			end:     func(_ chan core.KeyEvent, cancel context.CancelFunc) { cancel() },
			wantErr: "interrupted",
		},
		{
			name:    "closed keyboard",
			end:     func(keys chan core.KeyEvent, _ context.CancelFunc) { close(keys) },
			wantErr: "keyboard stream was unexpectedly closed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockHistory := NewMockHistoryRepo(t)
			mockHistory.EXPECT().FuzzySearch("").Return([]history.FuzzyMatch{{Request: "hi", Score: 100}})

			output := new(bytes.Buffer)
			picker := NewFuzzyPicker(output, mockHistory)

			keys := make(chan core.KeyEvent, 1)
			picker.SetInput(keys)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			tt.end(keys, cancel)

			_, err := picker.Pick(ctx)

			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.EqualError(t, err, tt.wantErr)
			}

			// The cursor is in the query line, which is above the matches, so clearing from there leaves nothing.
			list := "\r\033[K\033[J" + "fuzzy> \n" + "\033[7m> hi\033[0m" + "\033[1A\rfuzzy> "
			assert.Equal(t, list+"\r\033[K\033[J", output.String())
		})
	}
}

func TestFuzzyPicker_Pick_MaxDisplayLines(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	// Create more matches than maxDisplayLines (10)
	matches := make([]history.FuzzyMatch, 15)
	for i := 0; i < 15; i++ {
		matches[i] = history.FuzzyMatch{
			Request: fmt.Sprintf("test_%d", i),
			Score:   100 - i,
		}
	}

	mockHistory.On("FuzzySearch", "").Return(matches)

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 20)
	picker.SetInput(input)

	// Try to navigate down beyond maxDisplayLines
	for i := 0; i < 11; i++ {
		input <- core.KeyEvent{Key: core.KeyArrowDown}
	}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	// Should select the 10th item (index 9) since maxDisplayLines is 10
	assert.Equal(t, matches[9].Request, result)
}

func TestFuzzyPicker_Pick_BackspaceOnEmpty(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 2)
	picker.SetInput(input)

	// Try backspace on empty query - should do nothing
	input <- core.KeyEvent{Key: core.KeyBackspace}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_ArrowUpAtTop(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	matches := []history.FuzzyMatch{
		{Request: "first", Score: 100},
		{Request: "second", Score: 90},
	}

	mockHistory.On("FuzzySearch", "").Return(matches)

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 3)
	picker.SetInput(input)

	// Try to go up when already at top - should stay at first

	input <- core.KeyEvent{Key: core.KeyArrowUp}

	input <- core.KeyEvent{Key: core.KeyArrowUp}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Equal(t, "first", result)
}

func TestFuzzyPicker_Pick_IgnoreNewline(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 3)
	picker.SetInput(input)

	// Newline should be ignored in query
	input <- core.KeyEvent{Key: 0, Rune: '\n'}

	input <- core.KeyEvent{Key: core.KeyCtrlJ}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_IgnoreNonPrintableKeys(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 3)
	picker.SetInput(input)

	// Keys with non-zero Key value and zero Rune should be ignored
	input <- core.KeyEvent{Key: 999, Rune: 0}

	input <- core.KeyEvent{Key: core.KeyTab, Rune: 0}

	input <- core.KeyEvent{Key: core.KeyEnter}

	ctx := context.Background()
	result, err := picker.Pick(ctx)

	assert.NoError(t, err)
	assert.Empty(t, result)
}

func TestFuzzyPicker_Pick_Space(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "a").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "a b").Return([]history.FuzzyMatch{
		{Request: "a b", Score: 100},
	})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 4)
	picker.SetInput(input)

	input <- core.KeyEvent{Rune: 'a'}

	input <- core.KeyEvent{Key: core.KeySpace}

	input <- core.KeyEvent{Rune: 'b'}

	input <- core.KeyEvent{Key: core.KeyEnter}

	result, err := picker.Pick(context.Background())

	assert.NoError(t, err)
	assert.Equal(t, "a b", result)
}

func TestFuzzyPicker_Pick_SpacesAroundQueryDoNotHideMatches(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}

	mockHistory.On("FuzzySearch", "").Return([]history.FuzzyMatch{})
	mockHistory.On("FuzzySearch", "a").Return([]history.FuzzyMatch{
		{Request: "a", Score: 100},
	})

	picker := NewFuzzyPicker(output, mockHistory)
	input := make(chan core.KeyEvent, 4)
	picker.SetInput(input)

	input <- core.KeyEvent{Key: core.KeySpace}

	input <- core.KeyEvent{Rune: 'a'}

	input <- core.KeyEvent{Key: core.KeySpace}

	input <- core.KeyEvent{Key: core.KeyEnter}

	result, err := picker.Pick(context.Background())

	assert.NoError(t, err)
	assert.Equal(t, "a", result)
	assert.Contains(t, output.String(), pickerPrompt+" a ")
}

func TestFuzzyPicker_CursorStaysAtEndOfQuery(t *testing.T) {
	matches := []history.FuzzyMatch{
		{Request: "get balance", Score: 100},
		{Request: "get orders", Score: 90},
	}

	tests := []struct {
		name        string
		query       string
		wantQuery   string
		key         core.KeyEvent
		selectedIdx int
	}{
		{name: "character", query: "ge", key: core.KeyEvent{Rune: 't'}, wantQuery: "get"},
		{name: "space", query: "get", key: core.KeyEvent{Key: core.KeySpace}, wantQuery: "get "},
		{name: "backspace", query: "get", key: core.KeyEvent{Key: core.KeyBackspace}, wantQuery: "ge"},
		{name: "clear query", query: "get", key: core.KeyEvent{Key: core.KeyCtrlU}, wantQuery: ""},
		{name: "arrow down", query: "get", key: core.KeyEvent{Key: core.KeyArrowDown}, wantQuery: "get"},
		{name: "arrow up", query: "get", key: core.KeyEvent{Key: core.KeyArrowUp}, selectedIdx: 1, wantQuery: "get"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			mockHistory := &MockHistoryRepo{}
			mockHistory.On("FuzzySearch", strings.TrimSpace(tt.wantQuery)).Return(matches)

			picker := NewFuzzyPicker(output, mockHistory)
			state := &pickerState{query: tt.query, selectedIdx: tt.selectedIdx}

			_, done, err := picker.handlePickerKey(tt.key, state)

			assert.NoError(t, err)
			assert.False(t, done)
			assert.Equal(t, tt.wantQuery, state.query)
			// The position after the query is saved before the selection is drawn and restored after it.
			assert.Contains(t, output.String(), "\r"+pickerPrompt+tt.wantQuery+"\0337")
			assert.True(t, strings.HasSuffix(output.String(), "\0338"), "output: %q", output)
		})
	}
}

func TestFuzzyPicker_NoMatchesLineStays(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantQuery string
		key       core.KeyEvent
	}{
		{name: "character", query: "zz", key: core.KeyEvent{Rune: 'z'}, wantQuery: "zzz"},
		{name: "backspace", query: "zzz", key: core.KeyEvent{Key: core.KeyBackspace}, wantQuery: "zz"},
		{name: "clear query with empty history", query: "zzz", key: core.KeyEvent{Key: core.KeyCtrlU}, wantQuery: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			mockHistory := &MockHistoryRepo{}
			mockHistory.On("FuzzySearch", tt.wantQuery).Return([]history.FuzzyMatch{})

			picker := NewFuzzyPicker(output, mockHistory)

			_, done, err := picker.handlePickerKey(tt.key, &pickerState{query: tt.query})

			assert.NoError(t, err)
			assert.False(t, done)
			// After the line is printed, the cursor only goes back to the end of the query.
			want := "\033[90mNo matches\033[0m\033[1A\r" + pickerPrompt + tt.wantQuery
			assert.True(t, strings.HasSuffix(output.String(), want), "output: %q", output)
		})
	}
}

func TestFuzzyPicker_LinesFitInTerminalRow(t *testing.T) {
	longMatches := make([]history.FuzzyMatch, maxDisplayLines+5)
	for i := range longMatches {
		longMatches[i] = history.FuzzyMatch{Request: strings.Repeat("long request ", 10)}
	}

	longQuery := strings.Repeat("0123456789", 5)

	tests := []struct {
		name      string
		query     string
		wantQuery string
		matches   []history.FuzzyMatch
		key       core.KeyEvent
		width     int
	}{
		{
			name:      "query one column too long",
			query:     "01234567890123456789012345678901",
			key:       core.KeyEvent{Rune: '2'},
			width:     40,
			wantQuery: "fuzzy> ...45678901234567890123456789012",
		},
		{
			name:      "query that just fits",
			query:     "0123456789012345678901234567890",
			key:       core.KeyEvent{Rune: '1'},
			width:     40,
			wantQuery: "fuzzy> 01234567890123456789012345678901",
		},
		{
			name:      "long matches",
			query:     "lon",
			matches:   longMatches,
			key:       core.KeyEvent{Rune: 'g'},
			width:     40,
			wantQuery: "fuzzy> long",
		},
		{
			name:      "arrow down",
			query:     longQuery,
			matches:   longMatches,
			key:       core.KeyEvent{Key: core.KeyArrowDown},
			width:     40,
			wantQuery: "fuzzy> ...12345678901234567890123456789",
		},
		{
			name:      "wide characters and tabs",
			query:     "你",
			matches:   []history.FuzzyMatch{{Request: strings.Repeat("你好🎉", 20)}, {Request: strings.Repeat("\ta", 30)}},
			key:       core.KeyEvent{Rune: '好'},
			width:     40,
			wantQuery: "fuzzy> 你好",
		},
		{
			name:      "terminal narrower than the prompt",
			query:     longQuery,
			matches:   longMatches,
			key:       core.KeyEvent{Key: core.KeyArrowDown},
			width:     7,
			wantQuery: "...789",
		},
		{
			name:      "control character",
			query:     "ab",
			key:       core.KeyEvent{Rune: '\u009b'},
			width:     40,
			wantQuery: `fuzzy> ab\u009b`,
		},
		{
			name:      "control character that does not fit",
			query:     "\u0080" + longQuery[:25],
			key:       core.KeyEvent{Rune: '\u009f'},
			width:     40,
			wantQuery: `fuzzy> ...23456789012345678901234\u009f`,
		},
		{
			name:      "no matches in a narrow terminal",
			query:     "ab",
			key:       core.KeyEvent{Rune: 'c'},
			width:     5,
			wantQuery: "abc",
		},
	}

	codes := regexp.MustCompile(`\x1b(\[[0-9;]*[A-Za-z]|[78])`)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := new(bytes.Buffer)
			mockHistory := &MockHistoryRepo{}
			mockHistory.On("FuzzySearch", mock.Anything).Return(tt.matches)

			picker := NewFuzzyPicker(output, mockHistory)
			picker.size = func() (columns, rows int) { return tt.width, 0 }

			_, done, err := picker.handlePickerKey(tt.key, &pickerState{query: tt.query})

			assert.NoError(t, err)
			assert.False(t, done)
			assert.Contains(t, output.String(), "A\r"+tt.wantQuery)
			assert.NotContains(t, output.String(), "\t")
			assert.NotContains(t, output.String(), "\u009b")

			lines := strings.FieldsFunc(codes.ReplaceAllString(output.String(), ""), func(r rune) bool {
				return r == '\n' || r == '\r'
			})
			for _, line := range lines {
				assert.Less(t, textWidth([]rune(line)), tt.width, "line: %q", line)
			}
		})
	}
}

func TestFuzzyPicker_UnknownWidthKeepsLongLines(t *testing.T) {
	query := strings.Repeat("a", 200)
	request := strings.Repeat("b", 100)

	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", query).Return([]history.FuzzyMatch{{Request: request}})

	picker := NewFuzzyPicker(output, mockHistory)

	assert.NoError(t, picker.updateDisplay(&pickerState{query: query}))
	assert.Contains(t, output.String(), pickerPrompt+query+"\n")
	assert.Contains(t, output.String(), "> "+request+"\033[0m")
}

func TestFuzzyPicker_FollowsTerminalWidth(t *testing.T) {
	output := new(bytes.Buffer)
	mockHistory := &MockHistoryRepo{}
	mockHistory.On("FuzzySearch", mock.Anything).Return([]history.FuzzyMatch{})

	columns := 40
	picker := NewFuzzyPicker(output, mockHistory)
	picker.size = func() (int, int) { return columns, 0 }
	state := &pickerState{query: "a long query"}

	_, _, err := picker.handlePickerKey(core.KeyEvent{Rune: '1'}, state)
	assert.NoError(t, err)
	assert.True(t, strings.HasSuffix(output.String(), "\rfuzzy> a long query1"), "output: %q", output)

	// The terminal is resized while the picker is open.
	columns = 18

	_, _, err = picker.handlePickerKey(core.KeyEvent{Rune: '2'}, state)
	assert.NoError(t, err)
	assert.True(t, strings.HasSuffix(output.String(), "\rfuzzy> ...query12"), "output: %q", output)
}

// numberedMatches returns matches for the requests "request 1", "request 2" and so on.
func numberedMatches(count int) []history.FuzzyMatch {
	matches := make([]history.FuzzyMatch, count)
	for i := range matches {
		matches[i] = history.FuzzyMatch{Request: fmt.Sprintf("request %d", i+1), Score: count - i}
	}

	return matches
}

// pickerRows returns the rows of a picker that shows the first of the numberedMatches, with one of them selected,
// and then the note, if it is not empty.
func pickerRows(query string, shown, selected int, note string) string {
	rows := strings.TrimRight(pickerPrompt+query, " ")

	for i := 1; i <= shown; i++ {
		marker := "  "
		if i == selected {
			marker = "> "
		}

		rows += fmt.Sprintf("\n%srequest %d", marker, i)
	}

	if note != "" {
		rows += "\n" + note
	}

	return rows
}

func TestVisibleMatches(t *testing.T) {
	tests := []struct {
		name      string
		total     int
		rows      int
		wantShown int
		wantCount bool
	}{
		{name: "unknown height", total: 15, rows: 0, wantShown: 10, wantCount: true},
		{name: "unknown height, ten matches", total: 10, rows: 0, wantShown: 10},
		{name: "tall terminal", total: 15, rows: 24, wantShown: 10, wantCount: true},
		{name: "everything just fits", total: 15, rows: 13, wantShown: 10, wantCount: true},
		{name: "one row too few", total: 15, rows: 12, wantShown: 9, wantCount: true},
		{name: "ten matches just fit", total: 10, rows: 12, wantShown: 10},
		{name: "ten matches, one row too few", total: 10, rows: 11, wantShown: 8, wantCount: true},
		{name: "ten rows", total: 15, rows: 10, wantShown: 7, wantCount: true},
		{name: "few matches in ten rows", total: 3, rows: 10, wantShown: 3},
		{name: "one match and the count", total: 15, rows: 4, wantShown: 1, wantCount: true},
		{name: "no room for the count", total: 15, rows: 3, wantShown: 1},
		{name: "no room for matches", total: 15, rows: 2},
		{name: "one row", total: 15, rows: 1},
		{name: "no matches", total: 0, rows: 10},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shown, isCounted := visibleMatches(tt.total, tt.rows)

			assert.Equal(t, tt.wantShown, shown)
			assert.Equal(t, tt.wantCount, isCounted)
		})
	}
}

func TestFuzzyPicker_FitsInTerminalHeight(t *testing.T) {
	tests := []struct {
		name        string
		wantNote    string
		wantRequest string
		height      int
		matches     int
		wantShown   int
	}{
		{name: "tall terminal", height: 24, matches: 15, wantShown: 10, wantNote: "... and 5 more", wantRequest: "request 10"},
		{name: "everything just fits", height: 13, matches: 15, wantShown: 10, wantNote: "... and 5 more", wantRequest: "request 10"},
		{name: "ten rows", height: 10, matches: 15, wantShown: 7, wantNote: "... and 8 more", wantRequest: "request 7"},
		{name: "ten rows, ten matches", height: 10, matches: 10, wantShown: 7, wantNote: "... and 3 more", wantRequest: "request 7"},
		{name: "four rows", height: 4, matches: 15, wantShown: 1, wantNote: "... and 14 more", wantRequest: "request 1"},
		{name: "no room for the count", height: 3, matches: 15, wantShown: 1, wantRequest: "request 1"},
		{name: "no room for matches", height: 2, matches: 15},
		{name: "no matches", height: 3, wantNote: "No matches"},
		{name: "no room for the note", height: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockHistory := &MockHistoryRepo{}
			mockHistory.On("FuzzySearch", mock.Anything).Return(numberedMatches(tt.matches))

			terminal := newScreen(t, 40)
			terminal.height = tt.height

			// The picker opens in the last row of a full terminal, under the prompt of the editor.
			above := strings.Repeat("old\n", tt.height) + "->\n"
			terminal.write(above)

			picker := NewFuzzyPicker(writerFunc(func(p []byte) (int, error) {
				terminal.write(string(p))
				return len(p), nil
			}), mockHistory)
			picker.size = func() (columns, rows int) { return 40, tt.height }

			// All rows are compared, so a copy left in the scrollback is found too.
			assertShows := func(query string, selected int) {
				t.Helper()
				assert.Equal(t, above+pickerRows(query, tt.wantShown, selected, tt.wantNote), terminal.String())
				assert.LessOrEqual(t, terminal.top, tt.height, "the prompt is not on the screen")
			}

			require.NoError(t, picker.render(""))
			assertShows("", 1)

			state := &pickerState{}
			press := func(e core.KeyEvent) {
				t.Helper()

				_, done, err := picker.handlePickerKey(e, state)
				require.NoError(t, err)
				require.False(t, done)
			}

			press(core.KeyEvent{Rune: 'r'})
			assertShows("r", 1)
			press(core.KeyEvent{Rune: 'e'})
			assertShows("re", 1)
			press(core.KeyEvent{Key: core.KeyBackspace})
			assertShows("r", 1)

			for range maxDisplayLines + 1 {
				press(core.KeyEvent{Key: core.KeyArrowDown})
			}

			assertShows("r", tt.wantShown)

			request, done, err := picker.handlePickerKey(core.KeyEvent{Key: core.KeyEnter}, state)
			assert.NoError(t, err)
			assert.True(t, done)
			assert.Equal(t, tt.wantRequest, request)
		})
	}
}

func TestFuzzyPicker_FollowsTerminalHeight(t *testing.T) {
	tests := []struct {
		name         string
		wantNote     string
		wantQuery    string
		key          core.KeyEvent
		selected     int
		height       int
		wantShown    int
		wantSelected int
	}{
		{
			name: "shorter, down", key: core.KeyEvent{Key: core.KeyArrowDown}, selected: 10, height: 10,
			wantShown: 7, wantSelected: 7, wantNote: "... and 8 more",
		},
		{
			name: "shorter, up", key: core.KeyEvent{Key: core.KeyArrowUp}, selected: 10, height: 10,
			wantShown: 7, wantSelected: 7, wantNote: "... and 8 more",
		},
		{
			name: "shorter, up at the first match", key: core.KeyEvent{Key: core.KeyArrowUp}, selected: 1, height: 10,
			wantShown: 7, wantSelected: 1, wantNote: "... and 8 more",
		},
		{
			name: "shorter, key without an effect", key: core.KeyEvent{Key: core.KeyTab}, selected: 10, height: 10,
			wantShown: 7, wantSelected: 7, wantNote: "... and 8 more",
		},
		{
			name: "shorter, backspace without a query", key: core.KeyEvent{Key: core.KeyBackspace}, selected: 5, height: 10,
			wantShown: 7, wantSelected: 5, wantNote: "... and 8 more",
		},
		{
			name: "shorter, letter", key: core.KeyEvent{Rune: 'r'}, selected: 10, height: 10,
			wantShown: 7, wantSelected: 1, wantNote: "... and 8 more", wantQuery: "r",
		},
		{name: "only the query fits", key: core.KeyEvent{Key: core.KeyArrowDown}, selected: 10, height: 2},
		{
			name: "taller, down", key: core.KeyEvent{Key: core.KeyArrowDown}, selected: 7, height: 30,
			wantShown: 10, wantSelected: 8, wantNote: "... and 5 more",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockHistory := &MockHistoryRepo{}
			mockHistory.On("FuzzySearch", mock.Anything).Return(numberedMatches(15))

			terminal := newScreen(t, 40)
			terminal.height = 13

			if tt.height > terminal.height {
				terminal.height = 10
			}

			terminal.write("->\n")

			picker := NewFuzzyPicker(writerFunc(func(p []byte) (int, error) {
				terminal.write(string(p))
				return len(p), nil
			}), mockHistory)
			picker.size = func() (columns, rows int) { return 40, terminal.height }

			state := &pickerState{selectedIdx: tt.selected - 1}
			require.NoError(t, picker.updateDisplay(state))

			// The terminal is resized while the picker is open.
			terminal.height = tt.height

			_, done, err := picker.handlePickerKey(tt.key, state)
			require.NoError(t, err)
			require.False(t, done)
			assert.Equal(t, "->\n"+pickerRows(tt.wantQuery, tt.wantShown, tt.wantSelected, tt.wantNote), terminal.String())
			assert.Zero(t, terminal.top, "the prompt is not on the screen")
		})
	}
}

func TestFuzzyPicker_EnterAfterResize(t *testing.T) {
	tests := []struct {
		name        string
		wantRequest string
		selected    int
		rows        int
		wantRedraw  bool
	}{
		{name: "selected match fits", selected: 7, rows: 10, wantRequest: "request 7"},
		{name: "selected match does not fit", selected: 10, rows: 10, wantRedraw: true, wantRequest: "request 7"},
		{name: "no match fits", selected: 10, rows: 2, wantRedraw: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockHistory := &MockHistoryRepo{}
			mockHistory.On("FuzzySearch", "").Return(numberedMatches(15))

			output := new(bytes.Buffer)
			picker := NewFuzzyPicker(output, mockHistory)
			picker.size = func() (columns, rows int) { return 40, tt.rows }

			enter := core.KeyEvent{Key: core.KeyEnter}
			state := &pickerState{selectedIdx: tt.selected - 1}

			request, done, err := picker.handlePickerKey(enter, state)
			require.NoError(t, err)

			// Another match than the highlighted one is picked only after the user has seen it selected.
			if tt.wantRedraw {
				assert.False(t, done)
				assert.Empty(t, request)
				assert.Contains(t, output.String(), pickerPrompt)

				request, done, err = picker.handlePickerKey(enter, state)
				require.NoError(t, err)
			}

			assert.True(t, done)
			assert.Equal(t, tt.wantRequest, request)
		})
	}
}
