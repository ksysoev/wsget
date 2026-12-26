package edit

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerminalSize_NotATerminal(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "output"))
	require.NoError(t, err)

	defer func() { _ = file.Close() }()

	for _, w := range []io.Writer{file, new(bytes.Buffer)} {
		columns, rows := terminalSize(w)
		assert.Zero(t, columns)
		assert.Zero(t, rows)
	}
}

func TestCut(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		wantEnd   string
		wantStart string
		columns   int
	}{
		{name: "empty", text: "", columns: 5, wantEnd: "", wantStart: ""},
		{name: "fits exactly", text: "abcdefgh", columns: 8, wantEnd: "abcdefgh", wantStart: "abcdefgh"},
		{name: "one column too long", text: "abcdefgh", columns: 7, wantEnd: "abcd...", wantStart: "...efgh"},
		{name: "wide characters fit exactly", text: "你好世界", columns: 8, wantEnd: "你好世界", wantStart: "你好世界"},
		{name: "wide characters", text: "你好世界", columns: 7, wantEnd: "你好...", wantStart: "...世界"},
		{name: "half of a wide character", text: "你好世界", columns: 6, wantEnd: "你...", wantStart: "...界"},
		{name: "emoji", text: "🎉🎉🎉🎉", columns: 7, wantEnd: "🎉🎉...", wantStart: "...🎉🎉"},
		{name: "no room for the ellipsis", text: "abcdefgh", columns: 3, wantEnd: "abc", wantStart: "fgh"},
		{name: "no room for a wide character", text: "你好", columns: 1, wantEnd: "", wantStart: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantEnd, cutEnd(tt.text, tt.columns))
			assert.Equal(t, tt.wantStart, cutStart(tt.text, tt.columns))
		})
	}
}
