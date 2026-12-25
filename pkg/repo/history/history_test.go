package history

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
)

func TestNewHistory(t *testing.T) {
	expectedFileName := "test"
	history := NewHistory(expectedFileName)

	assert.NotNil(t, history, "expected non-nil history instance")
	assert.Equal(t, DefaultLimit, history.limit, "expected correct default limit")
	assert.Equal(t, 0, len(history.requests), "expected requests length 0")
	assert.Equal(t, 0, history.pos, "expected pos 0")
	assert.Equal(t, expectedFileName, history.fileName, "expected correct file name")
}

func TestHistory_NextRequest(t *testing.T) {
	tests := []struct {
		name        string
		expected    string
		initial     []string
		initialPos  int
		expectedPos int
	}{
		{
			name:        "EmptyHistory",
			initial:     []string{},
			initialPos:  0,
			expected:    "",
			expectedPos: 0,
		},
		{
			name:        "SingleRequestAtEnd",
			initial:     []string{"request1"},
			initialPos:  0,
			expected:    "",
			expectedPos: 1,
		},
		{
			name:        "SingleRequestPastEnd",
			initial:     []string{"request1"},
			initialPos:  1,
			expected:    "",
			expectedPos: 1,
		},
		{
			name:        "MultipleRequestsMoveForward",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  0,
			expected:    "request2",
			expectedPos: 1,
		},
		{
			name:        "MultipleRequestsAtEnd",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  2,
			expected:    "",
			expectedPos: 3,
		},
		{
			name:        "MultipleRequestsPastEnd",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  3,
			expected:    "",
			expectedPos: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			history := &History{
				requests: tt.initial,
				pos:      tt.initialPos,
			}

			got := history.NextRequest()
			assert.Equal(t, tt.expected, got, "unexpected next request")
			assert.Equal(t, tt.expectedPos, history.pos, "unexpected position after NextRequest")
		})
	}
}

func TestHistory_Close(t *testing.T) {
	tmpDir := os.TempDir()

	tests := []struct {
		name          string
		history       *History
		expectedLines []string
		expectError   bool
	}{
		{
			name:          "NoRequests",
			history:       &History{fileName: tmpDir + "/history_no_requests.txt", requests: []string{}, limit: 10},
			expectedLines: []string(nil),
			expectError:   false,
		},
		{
			name:          "IncorrectPath",
			history:       &History{fileName: tmpDir + "/incorrect/path.txt", requests: []string{"request1"}, limit: 10},
			expectedLines: []string(nil),
			expectError:   true,
		},
		{
			name:          "SingleRequest",
			history:       &History{fileName: tmpDir + "/history_single_request.txt", requests: []string{"request1"}, limit: 10},
			expectedLines: []string{"request1"},
			expectError:   false,
		},
		{
			name:          "MultipleRequests",
			history:       &History{fileName: tmpDir + "/history_multiple_requests.txt", requests: []string{"request1", "request2"}, limit: 10},
			expectedLines: []string{"request1", "request2"},
			expectError:   false,
		},
		{
			name:          "ExceedLimit",
			history:       &History{fileName: tmpDir + "/history_exceed_limit.txt", requests: []string{"req1", "req2", "req3"}, limit: 2},
			expectedLines: []string{"req2", "req3"},
			expectError:   false,
		},
		{
			name:          "EmptyLines",
			history:       &History{fileName: tmpDir + "/history_empty_lines.txt", requests: []string{"", "req1", "", "req2", "", "req3", ""}, limit: 10},
			expectedLines: []string{"req1", "req2", "req3"},
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Call the Close method
			err := tt.history.Close()
			if tt.expectError {
				assert.Error(t, err)
				return
			}

			assert.NoError(t, err)

			// Read the file and compare with expectedLines
			file, err := os.Open(tt.history.fileName)
			assert.NoError(t, err)

			defer func() { _ = file.Close() }()

			var lines []string

			scanner := bufio.NewScanner(file)
			for scanner.Scan() {
				lines = append(lines, scanner.Text())
			}

			assert.Equal(t, append([]string{formatHeader}, tt.expectedLines...), lines)
		})
	}
}

func TestHistory_Close_ShorterOverLonger(t *testing.T) {
	fileName := filepath.Join(t.TempDir(), "history")

	existing := strings.Repeat("a rather long old request\n", 20)
	assert.NoError(t, os.WriteFile(fileName, []byte(existing), 0o600))

	h := NewHistory(fileName)
	h.AddRequest("new1")
	h.AddRequest("multi\nline")

	assert.NoError(t, h.Close())

	content, err := os.ReadFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, formatHeader+"\nnew1\nmulti\\nline\n", string(content))

	loaded, err := LoadFromFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, []string{"new1", "multi\nline"}, loaded.requests)
}

func TestHistory_AddRequest(t *testing.T) {
	tests := []struct {
		name          string
		initial       []string
		newRequest    string
		expected      []string
		finalPosition int
	}{
		{
			name:          "AddUniqueRequest",
			initial:       []string{"request1"},
			newRequest:    "request2",
			expected:      []string{"request1", "request2"},
			finalPosition: 2,
		},
		{
			name:          "AddDuplicateRequest",
			initial:       []string{"request1"},
			newRequest:    "request1",
			expected:      []string{"request1"},
			finalPosition: 1,
		},
		{
			name:          "AddEmptyRequest",
			initial:       []string{"request1"},
			newRequest:    "",
			expected:      []string{"request1"},
			finalPosition: 1,
		},
		{
			name:          "AddAfterDuplicateRequest",
			initial:       []string{"request1", "request2"},
			newRequest:    "request2",
			expected:      []string{"request1", "request2"},
			finalPosition: 2,
		},
		{
			name:          "AddNewRequestAfterDuplicate",
			initial:       []string{"request1", "request1"},
			newRequest:    "request2",
			expected:      []string{"request1", "request1", "request2"},
			finalPosition: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			history := NewHistory("test")
			history.requests = tt.initial
			history.pos = len(tt.initial)

			history.AddRequest(tt.newRequest)
			assert.Equal(t, tt.expected, history.requests)
			assert.Equal(t, tt.finalPosition, history.pos)
		})
	}
}

func TestHistory_LoadHistory(t *testing.T) {
	tmDir := os.TempDir()

	tests := []struct {
		setup         func(fileName string) error
		name          string
		fileName      string
		expectedCount int
		expectedError bool
	}{
		{
			name:     "FileNotFound",
			fileName: tmDir + "/non_existent.txt",
			setup: func(_ string) error {
				return nil
			},
			expectedError: false,
		},
		{
			name:     "FileNotFound",
			fileName: tmDir + "/incorrect/path.txt",
			setup: func(_ string) error {
				return nil
			},
			expectedError: true,
		},
		{
			name:     "EmptyFile",
			fileName: tmDir + "/empty.txt",
			setup: func(fileName string) error {
				f, err := os.Create(fileName)
				if err != nil {
					return err
				}

				defer func() { _ = f.Close() }()

				return nil
			},
			expectedError: false,
			expectedCount: 0,
		},
		{
			name:     "SingleEntry",
			fileName: tmDir + "/single_entry.txt",
			setup: func(fileName string) error {
				f, err := os.Create(fileName)
				if err != nil {
					return err
				}

				defer func() { _ = f.Close() }()

				_, err = f.WriteString("entry1\n")

				return err
			},
			expectedError: false,
			expectedCount: 1,
		},
		{
			name:     "MultipleEntries",
			fileName: tmDir + "/multiple_entries.txt",
			setup: func(fileName string) error {
				f, err := os.Create(fileName)
				if err != nil {
					return err
				}

				defer func() { _ = f.Close() }()

				_, err = f.WriteString("entry1\nentry2\nentry3\n")

				return err
			},
			expectedError: false,
			expectedCount: 3,
		},
		{
			name:     "EmptyLines",
			fileName: tmDir + "/multiple_entries.txt",
			setup: func(fileName string) error {
				f, err := os.Create(fileName)
				if err != nil {
					return err
				}

				defer func() { _ = f.Close() }()

				_, err = f.WriteString("\nentry1\n\nentry2\n\nentry3\n\n")

				return err
			},
			expectedError: false,
			expectedCount: 3,
		},
		{
			name:     "SingleEntryWithoutTrailingNewline",
			fileName: tmDir + "/single_entry_no_newline.txt",
			setup: func(fileName string) error {
				return os.WriteFile(fileName, []byte("entry1"), 0o600)
			},
			expectedError: false,
			expectedCount: 1,
		},
		{
			name:     "LastEntryWithoutTrailingNewline",
			fileName: tmDir + "/last_entry_no_newline.txt",
			setup: func(fileName string) error {
				return os.WriteFile(fileName, []byte("entry1\nentry2\nentry3"), 0o600)
			},
			expectedError: false,
			expectedCount: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.setup(tt.fileName); err != nil {
				t.Fatalf("failed to set up test: %v", err)
			}

			history, err := LoadFromFile(tt.fileName)
			if tt.expectedError {
				assert.Error(t, err, "expected error but got nil")
			} else {
				assert.NoError(t, err, "unexpected error")
				assert.Equal(t, tt.expectedCount, len(history.requests), "unexpected number of requests loaded")
			}
		})
	}
}

func TestHistory_LoadHistory_LastLineWithoutNewlineSurvivesSave(t *testing.T) {
	fileName := filepath.Join(t.TempDir(), "history")

	err := os.WriteFile(fileName, []byte("first\nsecond\\nline\nlast"), 0o600)
	assert.NoError(t, err)

	loaded, err := LoadFromFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, []string{"first", "second\nline", "last"}, loaded.requests)

	assert.NoError(t, loaded.Close())

	content, err := os.ReadFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, formatHeader+"\nfirst\nsecond\\nline\nlast\n", string(content))
}

func TestHistory_RoundTrip(t *testing.T) {
	tests := []struct {
		name    string
		request string
	}{
		{name: "Plain", request: `{"msg":"hello"}`},
		{name: "RealNewline", request: "{\n  \"msg\": \"hello\"\n}"},
		{name: "LiteralBackslashN", request: `{"msg":"line1\nline2"}`},
		{name: "EscapedBackslash", request: `{"path":"C:\\dir"}`},
		{name: "EscapedBackslashBeforeN", request: `{"path":"C:\\new"}`},
		{name: "EscapedQuote", request: `{"msg":"say \"hi\""}`},
		{name: "TrailingBackslash", request: `tail\`},
		{name: "OnlyBackslashes", request: `\\\`},
		{name: "BackslashBeforeRealNewline", request: "one\\\ntwo"},
		{name: "LiteralBackslashNAndRealNewline", request: "{\n  \"msg\": \"line1\\nline2\"\n}"},
		{name: "SameAsHeader", request: formatHeader},
		{name: "InteriorCarriageReturnAndTab", request: "one\r\ttwo"},
		{name: "BackslashBeforeSpace", request: `one\ two`},
		{name: "BackslashBeforeTab", request: "one\\\ttwo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fileName := filepath.Join(t.TempDir(), "history")

			h := NewHistory(fileName)
			h.AddRequest("before")
			h.AddRequest(tt.request)
			h.AddRequest("after")

			assert.NoError(t, h.Close())

			loaded, err := LoadFromFile(fileName)
			assert.NoError(t, err)
			assert.Equal(t, []string{"before", tt.request, "after"}, loaded.requests)

			// A second save and load must not change the requests either.
			assert.NoError(t, loaded.Close())

			reloaded, err := LoadFromFile(fileName)
			assert.NoError(t, err)
			assert.Equal(t, []string{"before", tt.request, "after"}, reloaded.requests)
		})
	}
}

func TestHistory_LoadHistory_LegacyFileIsUpgradedOnSave(t *testing.T) {
	fileName := filepath.Join(t.TempDir(), "history")

	// A file saved by a version that escaped only newlines: no header, backslashes as they were typed.
	legacy := "{\"path\":\"C:\\\\dir\"}\n{\"msg\":\"say \\\"hi\\\"\"}\nmulti\\nline\n"
	assert.NoError(t, os.WriteFile(fileName, []byte(legacy), 0o600))

	want := []string{`{"path":"C:\\dir"}`, `{"msg":"say \"hi\""}`, "multi\nline"}

	loaded, err := LoadFromFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, want, loaded.requests)

	assert.NoError(t, loaded.Close())

	content, err := os.ReadFile(fileName)
	assert.NoError(t, err)
	assert.Equal(
		t,
		formatHeader+"\n"+`{"path":"C:\\\\dir"}`+"\n"+`{"msg":"say \\"hi\\""}`+"\n"+`multi\nline`+"\n",
		string(content),
	)

	reloaded, err := LoadFromFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, want, reloaded.requests)
}

func TestUnescapeRequest(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		expected string
	}{
		{name: "Empty", line: "", expected: ""},
		{name: "NoBackslash", line: "plain", expected: "plain"},
		{name: "Newline", line: `one\ntwo`, expected: "one\ntwo"},
		{name: "Backslash", line: `one\\two`, expected: `one\two`},
		{name: "BackslashThenN", line: `one\\ntwo`, expected: `one\ntwo`},
		{name: "BackslashThenNewline", line: `one\\\ntwo`, expected: "one\\\ntwo"},
		{name: "UnknownEscapeKept", line: `say \"hi\" \t`, expected: `say \"hi\" \t`},
		{name: "TrailingBackslashKept", line: `tail\`, expected: `tail\`},
		{name: "TrailingEscapedBackslash", line: `tail\\`, expected: `tail\`},
		{name: "MultiByte", line: `héllo\nwörld\\`, expected: "héllo\nwörld\\"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, unescapeRequest(tt.line))
		})
	}
}

func TestHistory_readRequests(t *testing.T) {
	errRead := errors.New("read failed")

	tests := []struct {
		reader   io.Reader
		wantErr  error
		name     string
		expected []string
	}{
		{
			name:     "Empty",
			reader:   strings.NewReader(""),
			expected: []string{},
		},
		{
			name:     "TrailingNewline",
			reader:   strings.NewReader("one\ntwo\n"),
			expected: []string{"one", "two"},
		},
		{
			name:     "NoTrailingNewline",
			reader:   strings.NewReader("one\ntwo"),
			expected: []string{"one", "two"},
		},
		{
			name:     "WhitespaceOnlyLastLine",
			reader:   strings.NewReader("one\n  \t"),
			expected: []string{"one"},
		},
		{
			name:     "EscapedNewlineInLastLine",
			reader:   strings.NewReader("one\ntwo\\nthree"),
			expected: []string{"one", "two\nthree"},
		},
		{
			name:     "LegacyKeepsOtherBackslashes",
			reader:   strings.NewReader("a\\\\b\\\"c\\\\nd\n"),
			expected: []string{"a\\\\b\\\"c\\\nd"},
		},
		{
			name:     "HeaderOnly",
			reader:   strings.NewReader(formatHeader + "\n"),
			expected: []string{},
		},
		{
			name:     "HeaderWithoutTrailingNewline",
			reader:   strings.NewReader(formatHeader),
			expected: []string{},
		},
		{
			name:     "HeaderThenEscapedRequests",
			reader:   strings.NewReader(formatHeader + "\n" + `one\\ntwo` + "\n" + `three\nfour`),
			expected: []string{`one\ntwo`, "three\nfour"},
		},
		{
			name:     "HeaderNotOnFirstLineIsARequest",
			reader:   strings.NewReader("one\n" + formatHeader + "\n" + `a\\b`),
			expected: []string{"one", formatHeader, `a\\b`},
		},
		{
			name:     "HeaderAfterBlankLines",
			reader:   strings.NewReader("\n  \n" + formatHeader + "\n" + `a\\b`),
			expected: []string{`a\b`},
		},
		{
			name:     "HeaderAndRequestsWithCRLF",
			reader:   strings.NewReader(formatHeader + "\r\n" + `one\\ntwo` + "\r\n" + `three\nfour` + "\r\n"),
			expected: []string{`one\ntwo`, "three\nfour"},
		},
		{
			name:     "ReadErrorAfterData",
			reader:   io.MultiReader(strings.NewReader("one\ntw"), iotest.ErrReader(errRead)),
			wantErr:  errRead,
			expected: []string{"one"},
		},
		{
			name:     "ReadErrorAtStart",
			reader:   iotest.ErrReader(errRead),
			wantErr:  errRead,
			expected: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHistory("")

			err := h.readRequests(tt.reader)

			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.expected, h.requests)
		})
	}
}

// fakeFile is a history file whose writes and close can be made to fail.
type fakeFile struct {
	writeErr error
	closeErr error
	written  strings.Builder
	closed   int
}

func (f *fakeFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}

	return f.written.Write(p)
}

func (f *fakeFile) Close() error {
	f.closed++

	return f.closeErr
}

func TestHistory_saveRequests(t *testing.T) {
	errWrite := errors.New("write failed")
	errClose := errors.New("close failed")

	// A request larger than the write buffer reaches the file while it is written, not on flush.
	largeRequest := strings.Repeat("a", 2*bufio.NewWriter(io.Discard).Size())

	tests := []struct {
		writeErr    error
		closeErr    error
		name        string
		wantMessage string
		expected    string
		requests    []string
	}{
		{
			name:     "Success",
			requests: []string{"one", "two\nthree"},
			expected: formatHeader + "\none\ntwo\\nthree\n",
		},
		{
			name:        "WriteFails",
			requests:    []string{largeRequest},
			writeErr:    errWrite,
			wantMessage: "failed to write to history file",
		},
		{
			name:        "FlushFails",
			requests:    []string{"one"},
			writeErr:    errWrite,
			wantMessage: "failed to flush history file",
		},
		{
			name:        "CloseFails",
			requests:    []string{"one"},
			closeErr:    errClose,
			wantMessage: "failed to close history file",
			expected:    formatHeader + "\none\n",
		},
		{
			name:        "WriteAndCloseFail",
			requests:    []string{largeRequest},
			writeErr:    errWrite,
			closeErr:    errClose,
			wantMessage: "failed to write to history file",
		},
		{
			name:        "FlushAndCloseFail",
			requests:    []string{"one"},
			writeErr:    errWrite,
			closeErr:    errClose,
			wantMessage: "failed to flush history file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHistory("history")
			h.requests = tt.requests

			f := &fakeFile{writeErr: tt.writeErr, closeErr: tt.closeErr}

			err := h.saveRequests(f)

			assert.Equal(t, 1, f.closed, "the file must be closed exactly once")
			assert.Equal(t, tt.expected, f.written.String())

			if tt.writeErr == nil && tt.closeErr == nil {
				assert.NoError(t, err)

				return
			}

			assert.ErrorContains(t, err, tt.wantMessage)

			if tt.writeErr != nil {
				assert.ErrorIs(t, err, tt.writeErr)
			}

			if tt.closeErr != nil {
				assert.ErrorIs(t, err, tt.closeErr)
			}
		})
	}
}

func TestLoadFromFile_Directory(t *testing.T) {
	// Depending on the platform a directory fails on open (Linux) or on the first read (macOS);
	// either way no history may be returned.
	history, err := LoadFromFile(t.TempDir())

	assert.Error(t, err)
	assert.Nil(t, history)
}

func TestPrevRequest(t *testing.T) {
	tests := []struct {
		name        string
		expected    string
		initial     []string
		initialPos  int
		expectedPos int
	}{
		{
			name:        "EmptyHistory",
			initial:     []string{},
			initialPos:  0,
			expected:    "",
			expectedPos: 0,
		},
		{
			name:        "SingleRequest",
			initial:     []string{"request1"},
			initialPos:  1,
			expected:    "request1",
			expectedPos: 0,
		},
		{
			name:        "MultipleRequests",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  3,
			expected:    "request3",
			expectedPos: 2,
		},
		{
			name:        "AtStartOfList",
			initial:     []string{"request1", "request2"},
			initialPos:  0,
			expected:    "",
			expectedPos: 0,
		},
		{
			name:        "AfterResetPosition",
			initial:     []string{"request1", "request2"},
			initialPos:  2,
			expected:    "request2",
			expectedPos: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			history := &History{
				requests: tt.initial,
				pos:      tt.initialPos,
			}

			got := history.PrevRequest()
			assert.Equal(t, tt.expected, got, "unexpected previous request")
			assert.Equal(t, tt.expectedPos, history.pos, "unexpected position after PrevRequest")
		})
	}
}

func TestResetPosition(t *testing.T) {
	tests := []struct {
		name        string
		initial     []string
		initialPos  int
		expectedPos int
	}{
		{
			name:        "EmptyHistory",
			initial:     []string{},
			initialPos:  0,
			expectedPos: 0,
		},
		{
			name:        "ResetFromMiddle",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  1,
			expectedPos: 3,
		},
		{
			name:        "ResetFromEnd",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  3,
			expectedPos: 3,
		},
		{
			name:        "ResetFromBeginning",
			initial:     []string{"request1", "request2", "request3"},
			initialPos:  0,
			expectedPos: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			history := &History{
				requests: tt.initial,
				pos:      tt.initialPos,
			}

			history.ResetPosition()
			assert.Equal(t, tt.expectedPos, history.pos, "unexpected position after ResetPosition")
		})
	}
}

func TestParseWordsFromRequest(t *testing.T) {
	tests := []struct {
		name     string
		request  string
		expected []string
	}{
		{
			name:     "EmptyRequest",
			request:  "",
			expected: []string(nil),
		},
		{
			name:     "SingleWord",
			request:  "hello",
			expected: []string{"hello"},
		},
		{
			name:     "MultipleWords",
			request:  "hello world",
			expected: []string{"hello", "world"},
		},
		{
			name:     "WordsWithSpecialCharacters",
			request:  "hello, world!",
			expected: []string{"hello", "world"},
		},
		{
			name:     "MixedCaseWords",
			request:  "Hello WoRLd",
			expected: []string{"Hello", "WoRLd"},
		},
		{
			name:     "WordsWithNumbers",
			request:  "hello123 world456",
			expected: []string{"hello123", "world456"},
		},
		{
			name:     "PunctuationOnly",
			request:  ".,!?;",
			expected: []string(nil),
		},
		{
			name:     "WordsWithUnderscores",
			request:  "hello_world test_case",
			expected: []string{"hello_world", "test_case"},
		},
		{
			name:     "WordsWithHyphens",
			request:  "co-operate re-enter",
			expected: []string{"co-operate", "re-enter"},
		},
		{
			name:     "WhitespaceOnly",
			request:  "   ",
			expected: []string(nil),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parseWordsFromRequest(tt.request)
			assert.Equal(t, tt.expected, result, "unexpected result for request: %s", tt.request)
		})
	}
}

func TestHistory_AddWordsToIndex(t *testing.T) {
	index := NewDictionary(nil)
	history := &History{
		index: index,
	}

	expectedWords := []string{"hello", "world"}

	history.AddWordsToIndex(expectedWords)
	assert.Equal(t, index.words, expectedWords, "unexpected index state after AddWordsToIndex")
}

func TestHistory_Search(t *testing.T) {
	index := NewDictionary([]string{"hello"})
	history := &History{
		index: index,
	}

	word := history.Search("hell")

	assert.Equal(t, "hello", word, "unexpected word")
}

func TestHistory_NewFileIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	tests := []struct {
		create func(fileName string) error
		name   string
	}{
		{
			name: "created by LoadFromFile",
			create: func(fileName string) error {
				_, err := LoadFromFile(fileName)

				return err
			},
		},
		{
			name: "created by Close",
			create: func(fileName string) error {
				h := NewHistory(fileName)
				h.AddRequest("request")

				return h.Close()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fileName := filepath.Join(t.TempDir(), "history")

			assert.NoError(t, tt.create(fileName))

			info, err := os.Stat(fileName)
			assert.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		})
	}
}

func TestHistory_ExistingFileIsRestrictedToOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	const content = formatHeader + "\nrequest\n"

	actions := []struct {
		run  func(fileName string) error
		name string
	}{
		{
			name: "LoadFromFile",
			run: func(fileName string) error {
				h, err := LoadFromFile(fileName)
				if err != nil {
					return err
				}

				if len(h.requests) != 1 || h.requests[0] != "request" {
					return errors.New("unexpected requests loaded")
				}

				return nil
			},
		},
		{
			name: "Close",
			run: func(fileName string) error {
				h := NewHistory(fileName)
				h.AddRequest("request")

				return h.Close()
			},
		},
	}

	modes := []struct {
		name     string
		mode     os.FileMode
		expected os.FileMode
	}{
		{name: "readable by all", mode: 0o644, expected: 0o600},
		{name: "writable by group", mode: 0o664, expected: 0o600},
		{name: "readable by group", mode: 0o640, expected: 0o600},
		{name: "accessible by all", mode: 0o777, expected: 0o700},
		{name: "already owner only", mode: 0o600, expected: 0o600},
	}

	for _, action := range actions {
		for _, tt := range modes {
			t.Run(action.name+" "+tt.name, func(t *testing.T) {
				fileName := filepath.Join(t.TempDir(), "history")

				assert.NoError(t, os.WriteFile(fileName, []byte(content), 0o600))
				// Chmod sets the mode exactly, whatever the umask is.
				assert.NoError(t, os.Chmod(fileName, tt.mode))

				assert.NoError(t, action.run(fileName))

				info, err := os.Stat(fileName)
				assert.NoError(t, err)
				assert.Equal(t, tt.expected, info.Mode().Perm())

				saved, err := os.ReadFile(fileName)
				assert.NoError(t, err)
				assert.Equal(t, content, string(saved))
			})
		}
	}
}

func TestLoadFromFile_ReadOnlyFileKeepsOwnerPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	fileName := filepath.Join(t.TempDir(), "history")

	assert.NoError(t, os.WriteFile(fileName, []byte("request\n"), 0o600))
	assert.NoError(t, os.Chmod(fileName, 0o444))

	h, err := LoadFromFile(fileName)
	assert.NoError(t, err)
	assert.Equal(t, []string{"request"}, h.requests)

	info, err := os.Stat(fileName)
	assert.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())
}

func TestRestrictToOwner_ClosedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	f, err := os.Create(filepath.Join(t.TempDir(), "history"))
	assert.NoError(t, err)
	assert.NoError(t, f.Close())

	assert.ErrorIs(t, restrictToOwner(f), os.ErrClosed)
}

// unrestrictableFile is a history file that group and others can read and whose mode cannot be changed,
// like a file that belongs to another user.
type unrestrictableFile struct {
	bytes.Buffer
	mode   os.FileMode
	closed bool
}

func (f *unrestrictableFile) Stat() (os.FileInfo, error) {
	return fakeFileInfo{mode: f.mode}, nil
}

func (f *unrestrictableFile) Chmod(os.FileMode) error {
	return os.ErrPermission
}

func (f *unrestrictableFile) Close() error {
	f.closed = true

	return nil
}

// fakeFileInfo is a file info that reports only a mode.
type fakeFileInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (i fakeFileInfo) Mode() os.FileMode {
	return i.mode
}

func TestHistory_Save_SavesWhenPermissionsCannotBeRestricted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	h := NewHistory("history")
	h.AddRequest("request")

	f := &unrestrictableFile{mode: 0o644}

	err := h.save(f)

	assert.ErrorIs(t, err, os.ErrPermission)
	assert.ErrorContains(t, err, `failed to restrict permissions of history file "history"`)
	assert.Equal(t, formatHeader+"\nrequest\n", f.String())
	assert.True(t, f.closed)
}

func TestRestrictToOwner_SkipsFilesThatAreNotRegular(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	// A history file that is a symbolic link to a device, as in `ln -s /dev/null history`.
	f, err := os.Open(os.DevNull)
	assert.NoError(t, err)

	defer func() { _ = f.Close() }()

	before, err := f.Stat()
	assert.NoError(t, err)

	assert.NoError(t, restrictToOwner(f))

	after, err := f.Stat()
	assert.NoError(t, err)
	assert.Equal(t, before.Mode(), after.Mode())

	// Changing the mode is not even tried: it would fail here.
	assert.NoError(t, restrictToOwner(&unrestrictableFile{mode: os.ModeDevice | os.ModeCharDevice | 0o666}))
	assert.ErrorIs(t, restrictToOwner(&unrestrictableFile{mode: 0o666}), os.ErrPermission)
}
