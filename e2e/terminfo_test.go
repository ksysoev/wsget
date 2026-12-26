//go:build e2e

package e2e

import (
	"bytes"
	endian "encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// unknownTerm is a terminal that no system describes and wsget has no built-in keys for.
const unknownTerm = "wsget-e2e"

// noEntryWarning is what wsget prints when it starts in unknownTerm without a terminfo entry.
const noEntryWarning = `Warning: no terminfo entry for "` + unknownTerm + `", some keys may not work` + "\r\n"

// The numbers of string capabilities in a terminfo entry, as in term.h of ncurses.
const (
	capKeyDown    = 61
	capKeyLeft    = 79
	capKeyRight   = 83
	capKeyUp      = 87
	capKeypadXmit = 89
)

// applicationKeys are the capabilities of a terminal that sends the arrow keys as listed only in application mode.
var applicationKeys = map[int]string{
	capKeyUp:      keyAppUp,
	capKeyDown:    keyAppDown,
	capKeyLeft:    keyAppLeft,
	capKeyRight:   keyAppRight,
	capKeypadXmit: applicationKeysOn + "\x1b=",
}

// writeTerminfo writes a compiled terminfo entry for unknownTerm, in the format of term(5), and returns its directory.
// The entry has the given capabilities. All the others have the same sequence, which no test sends.
func writeTerminfo(t *testing.T, capabilities map[int]string) string {
	t.Helper()

	const (
		magic = 0o432
		// stringCount covers the capabilities of all the keys wsget reads: the last one is F12, number 217.
		stringCount = 218
		// The length of names must be even: the format asks for a padding byte otherwise.
		names = unknownTerm + "\x00"
	)

	var entry bytes.Buffer

	table := "\x1b[unused~\x00"
	offsets := make([]int16, stringCount)

	for number, value := range capabilities {
		offsets[number] = int16(len(table)) //nolint:gosec // the table is small
		table += value + "\x00"
	}

	// The header: the magic number and the sizes of the names, booleans, numbers, strings and string table.
	// Then the names, and for every string its offset in the table.
	header := []int16{magic, int16(len(names)), 0, 0, stringCount, int16(len(table))} //nolint:gosec // the table is small
	for _, part := range []any{header, []byte(names), offsets, []byte(table)} {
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

// breakTerminfo damages the entry that writeTerminfo wrote to dir: the value of its last capability, the F12 key,
// is now past the end of the file. wsget can still read the arrow keys, but fails to open the keyboard.
func breakTerminfo(t *testing.T, dir string) {
	t.Helper()

	const (
		headerSize = 12
		f12Offset  = headerSize + len(unknownTerm) + 1 + 2*217
	)

	path := filepath.Join(dir, unknownTerm[:1], unknownTerm)

	entry, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read a terminfo entry: %v", err)
	}

	endian.LittleEndian.PutUint16(entry[f12Offset:], 0x7000)

	if err := os.WriteFile(path, entry, 0o600); err != nil { //nolint:gosec // a temporary directory
		t.Fatalf("failed to write a terminfo entry: %v", err)
	}
}

func TestTerminfo_EntryOutsideTerminfoVariable(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url,
		"TERM="+unknownTerm, "TERMINFO="+t.TempDir(), "TERMINFO_DIRS="+writeTerminfo(t, nil))
	term.submit(t, "hello")
	term.waitForReply(t, "hello")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("hello")}, srv.messages())
	assert.NotContains(t, term.stdout.String(), "Warning")
}

func TestTerminfo_NoEntryStartsWithWarning(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	saveRequests(t, configDir, "older", "newer")

	term := startEditor(t, srv.url,
		"WSGET_CONFIG_DIR="+configDir, "TERM="+unknownTerm, "TERMINFO="+t.TempDir(), "TERMINFO_DIRS=")

	term.press(t, keyUp)
	term.waitFor(t, "newer")
	term.press(t, keyUp)
	term.waitFor(t, "older")
	term.press(t, "\x1b[B")
	term.waitFor(t, "newer")
	term.press(t, "\x1b[D")
	term.waitFor(t, "\b")
	term.press(t, "\x1b[D")
	term.waitFor(t, "\b")
	term.press(t, "\x1b[C")
	term.waitFor(t, "e")
	term.press(t, "\x1b[3~")
	term.waitFor(t, "\rnewe\rnewe")
	term.press(t, "X")
	term.waitFor(t, "X")
	term.pressEnter(t)
	term.waitForReply(t, "neweX")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("neweX")}, srv.messages())
	assert.Equal(t, 1, strings.Count(term.stdout.String(), noEntryWarning), term.stdout.String())
}

func TestTerminfo_NoWarning(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		args []string
	}{
		{name: "built-in keys", env: []string{"TERM=xterm-unknown"}},
		{name: "no keyboard input", env: []string{"TERM=" + unknownTerm}, args: []string{"--no-input"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			env := append([]string{"TERMINFO=" + t.TempDir(), "TERMINFO_DIRS="}, tt.env...)
			term := startTerminal(t, env, append(tt.args, srv.url, "-r", "hello", "-w", "5")...)
			res := term.wait(t)

			assert.Equal(t, 0, res.exitCode, res.output())
			assert.Contains(t, res.stdout, "hello")
			assert.NotContains(t, res.stdout, "Warning")
		})
	}
}

func TestTerminfo_BrokenSetupFails(t *testing.T) {
	damaged := writeTerminfo(t, nil)
	breakTerminfo(t, damaged)

	tests := []struct {
		name string
		env  []string
	}{
		{name: "TERM is not set", env: []string{"TERM="}},
		{name: "damaged in TERMINFO", env: []string{"TERM=" + unknownTerm, "TERMINFO=" + damaged, "TERMINFO_DIRS="}},
		{
			name: "damaged outside TERMINFO",
			env:  []string{"TERM=" + unknownTerm, "TERMINFO=" + t.TempDir(), "TERMINFO_DIRS=" + damaged},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startHangingServer(t)

			term := startTerminal(t, tt.env, srv.url)
			res := term.wait(t)

			assert.Equal(t, 1, res.exitCode, res.output())
			// In a terminal, stderr is part of stdout: the error must be all there is.
			assert.Regexp(t, `^Error: keyboard input failed: [^\r\n]*\r\n$`, res.stdout)
		})
	}
}
