//go:build e2e

package e2e

import (
	"bytes"
	endian "encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// unknownTerm is a terminal that no system describes and wsget has no built-in keys for.
const unknownTerm = "wsget-e2e"

// writeTerminfo writes a compiled terminfo entry for unknownTerm, in the format of term(5), and returns its directory.
// Every special key in it has the same sequence, which no test sends.
func writeTerminfo(t *testing.T) string {
	t.Helper()

	const (
		magic = 0o432
		// stringCount covers the capabilities of all the keys wsget reads: the last one is F12, number 217.
		stringCount = 218
		// The length of names must be even: the format asks for a padding byte otherwise.
		names = unknownTerm + "\x00"
		table = "\x1b[unused~\x00"
	)

	var entry bytes.Buffer

	// The header: the magic number and the sizes of the names, booleans, numbers, strings and string table.
	// Then the names, and for every string its offset in the table, which is 0 for all of them.
	header := []int16{magic, int16(len(names)), 0, 0, stringCount, int16(len(table))}
	for _, part := range []any{header, []byte(names), make([]int16, stringCount), []byte(table)} {
		if err := endian.Write(&entry, endian.LittleEndian, part); err != nil {
			t.Fatalf("failed to build a terminfo entry: %v", err)
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, unknownTerm[:1], unknownTerm)

	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("failed to create a terminfo directory: %v", err)
	}

	if err := os.WriteFile(path, entry.Bytes(), 0o600); err != nil {
		t.Fatalf("failed to write a terminfo entry: %v", err)
	}

	return dir
}

func TestTerminfo_EntryOutsideTerminfoVariable(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url,
		"TERM="+unknownTerm, "TERMINFO="+t.TempDir(), "TERMINFO_DIRS="+writeTerminfo(t))
	term.submit(t, "hello")
	term.waitForReply(t, "hello")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("hello")}, srv.messages())
}

func TestTerminfo_NoEntryFails(t *testing.T) {
	srv := startHangingServer(t)

	term := startTerminal(t, []string{"TERM=" + unknownTerm, "TERMINFO=" + t.TempDir(), "TERMINFO_DIRS="}, srv.url)
	res := term.wait(t)

	assert.Equal(t, 1, res.exitCode, res.output())
	// In a terminal, stderr is part of stdout: the error must be all there is.
	assert.Regexp(t, `^Error: keyboard input failed: [^\r\n]*unsupported terminal\r\n$`, res.stdout)
}
