package terminal

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapeControls(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "empty", text: "", want: ""},
		{name: "escape code", text: "a\x1b[2Jb", want: `a\u001b[2Jb`},
		{name: "colour", text: "\x1b[31mred\x1b[0m", want: `\u001b[31mred\u001b[0m`},
		{name: "one-character CSI", text: "a\u009b2Jb", want: `a\u009b2Jb`},
		{name: "newline and tab", text: "a\n\tb\n", want: "a\n\tb\n"},
		{name: "CRLF", text: "a\r\nb\r\n", want: "a\r\nb\r\n"},
		{name: "carriage return in a line", text: "a\rb", want: `a\u000db`},
		{name: "carriage return at the end", text: "a\r", want: `a\u000d`},
		{name: "two carriage returns before a newline", text: "a\r\r\nb", want: "a\\u000d\r\nb"},
		{name: "other text", text: "é ü 日本語 👩‍💻 \u00a0 <&%s> \\u001b", want: "é ü 日本語 👩‍💻 \u00a0 <&%s> \\u001b"},
		{name: "replacement character", text: "a\ufffdb", want: "a\ufffdb"},
		{name: "control byte outside UTF-8", text: "a\x9b2Jb", want: `a\u009b2Jb`},
		{name: "overlong ESC", text: "\xc0\x9b[2J", want: "\xc0\\u009b[2J"},
		{name: "other invalid UTF-8", text: "caf\xe9 \xff", want: "caf\xe9 \xff"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, EscapeControls(tt.text))
		})
	}
}

func TestEscapeControls_EveryControlCharacter(t *testing.T) {
	for char := rune(0); char <= 0xff; char++ {
		want := string(char)

		if (char < 0x20 && char != '\n' && char != '\t') || (char >= 0x7f && char <= 0x9f) {
			want = fmt.Sprintf(`\u%04x`, char)
		}

		assert.Equal(t, "a"+want+"b", EscapeControls("a"+string(char)+"b"), "U+%04X", char)
	}
}

// openTerminal returns the program's side of a new pseudo-terminal and the user's side, which reads what is shown.
func openTerminal(t *testing.T) (program, user *os.File) {
	t.Helper()

	user, program, err := pty.Open()
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = program.Close()
		_ = user.Close()
	})

	return program, user
}

func TestIsTerminal(t *testing.T) {
	program, _ := openTerminal(t)

	file, err := os.Create(filepath.Join(t.TempDir(), "output"))
	require.NoError(t, err)

	defer func() { _ = file.Close() }()

	assert.True(t, IsTerminal(program))
	assert.False(t, IsTerminal(file))
	assert.False(t, IsTerminal(new(bytes.Buffer)))
	assert.False(t, IsTerminal(nil))
}

func TestFprintf(t *testing.T) {
	const text = "a\x1b[2Jb\u009b"

	var buf bytes.Buffer

	require.NoError(t, Fprintf(&buf, "Error: %s\n", text))
	assert.Equal(t, "Error: "+text+"\n", buf.String())

	program, user := openTerminal(t)
	require.NoError(t, Fprintf(program, "Error: %s\n", text))

	// The terminal shows a newline as "\r\n".
	want := `Error: a\u001b[2Jb\u009b` + "\r\n"
	shown := make([]byte, len(want))

	_, err := io.ReadFull(user, shown)
	require.NoError(t, err)
	assert.Equal(t, want, string(shown))
}

func TestFprintf_ReturnsWriteError(t *testing.T) {
	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())

	assert.ErrorIs(t, Fprintf(writer, "text"), io.ErrClosedPipe)
}

func TestNewWriter(t *testing.T) {
	const text = "Error: 100%s\ta\x1b[2Jb\a\n"

	var buf bytes.Buffer

	n, err := NewWriter(&buf).Write([]byte(text))
	require.NoError(t, err)
	assert.Equal(t, len(text), n)
	assert.Equal(t, text, buf.String())

	program, user := openTerminal(t)

	n, err = NewWriter(program).Write([]byte(text))
	require.NoError(t, err)
	assert.Equal(t, len(text), n, "the length of the escaped text must not be returned")

	// The terminal shows a newline as "\r\n".
	want := "Error: 100%s\ta" + `\u001b[2Jb\u0007` + "\r\n"
	shown := make([]byte, len(want))

	_, err = io.ReadFull(user, shown)
	require.NoError(t, err)
	assert.Equal(t, want, string(shown))
}

func TestNewWriter_ReturnsWriteError(t *testing.T) {
	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())

	n, err := NewWriter(writer).Write([]byte("text"))

	assert.Zero(t, n)
	assert.ErrorIs(t, err, io.ErrClosedPipe)
}
