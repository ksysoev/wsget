package input

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testMagic     = 0o432
	testMagicWide = 0o1036

	// What the terminfo entries of real terminals have for smkx, and for kcuu1 in normal mode.
	testKeypadXmit = "\x1b[?1h\x1b="
	testNormalUp   = "\x1b[A"
)

// buildTerminfo returns a compiled terminfo entry with the given values of kcuu1 and smkx. An empty one is absent.
// The entry has one number, whose size depends on magic, and names of an odd length, which need a padding byte.
func buildTerminfo(magic uint16, up, keypadXmit string) []byte {
	const (
		names  = "ab"
		absent = 0xFFFF
		count  = keypadXmitCapability + 1
	)

	numberSize := 2
	if magic == testMagicWide {
		numberSize = 4
	}

	offsets := make([]uint16, count)
	for i := range offsets {
		offsets[i] = absent
	}

	table := "unused\x00"

	for number, value := range map[int]string{keyUpCapability: up, keypadXmitCapability: keypadXmit} {
		if value != "" {
			offsets[number] = uint16(len(table)) //nolint:gosec // the table is small
			table += value + "\x00"
		}
	}

	header := []uint16{magic, uint16(len(names) + 1), 0, 1, count, uint16(len(table))} //nolint:gosec // the table is small

	var entry []byte
	for _, size := range header {
		entry = binary.LittleEndian.AppendUint16(entry, size)
	}

	entry = append(entry, names+"\x00\x00"...)
	entry = append(entry, make([]byte, numberSize)...)

	for _, offset := range offsets {
		entry = binary.LittleEndian.AppendUint16(entry, offset)
	}

	return append(entry, table...)
}

// writeEntry writes a terminfo entry of term to the subdirectory sub of dir.
func writeEntry(t *testing.T, dir, sub, term string, entry []byte) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(dir, sub), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, sub, term), entry, 0o600))
}

func TestNeedsApplicationKeys_Entry(t *testing.T) {
	application := buildTerminfo(testMagic, applicationUp, testKeypadXmit)

	tests := []struct {
		name  string
		term  string
		sub   string
		entry []byte
		want  bool
	}{
		{name: "Ghostty", term: "xterm-ghostty", sub: "x", entry: application, want: true},
		{name: "directory named by code", term: "xterm-ghostty", sub: "78", entry: application, want: true},
		{name: "screen in xterm", term: "screen.xterm-256color", sub: "s", entry: application, want: true},
		{name: "tmux", term: "tmux-256color", sub: "t", entry: application, want: true},
		{
			name:  "wide numbers",
			term:  "xterm-ghostty",
			sub:   "x",
			entry: buildTerminfo(testMagicWide, applicationUp, testKeypadXmit),
			want:  true,
		},
		{
			name:  "normal mode in the entry",
			term:  "screen.putty",
			sub:   "s",
			entry: buildTerminfo(testMagic, testNormalUp, testKeypadXmit),
		},
		{name: "no smkx", term: "eterm-color", sub: "e", entry: buildTerminfo(testMagic, applicationUp, "")},
		{name: "smkx without the mode", term: "screen3", sub: "s", entry: buildTerminfo(testMagic, applicationUp, "\x1b=")},
		{name: "no kcuu1", term: "dumb", sub: "d", entry: buildTerminfo(testMagic, "", testKeypadXmit)},
		{name: "the library does not read the entry of xterm", term: "xterm", sub: "x", entry: application},
		{name: "unknown format uses built-in keys", term: "screen-bce", sub: "s", entry: make([]byte, 100), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeEntry(t, dir, tt.sub, tt.term, tt.entry)

			t.Setenv("TERM", tt.term)
			t.Setenv("TERMINFO", dir)

			assert.Equal(t, tt.want, needsApplicationKeys())
		})
	}
}

func TestNeedsApplicationKeys_NoEntry(t *testing.T) {
	tests := []struct {
		term string
		want bool
	}{
		{term: "screen", want: true},
		{term: "screen-256color", want: true},
		{term: "screen.putty", want: true},
		{term: "screen.xterm-256color"},
		{term: "screen.linux"},
		{term: "screen-bce.Eterm"},
		{term: "xterm"},
		{term: "xterm-256color"},
		{term: "xterm-ghostty"},
		{term: "rxvt-unicode"},
		{term: "linux"},
		{term: "tmux-256color"},
		{term: ""},
	}

	for _, tt := range tests {
		t.Run(tt.term, func(t *testing.T) {
			t.Setenv("TERM", tt.term)
			t.Setenv("TERMINFO", t.TempDir())

			assert.Equal(t, tt.want, needsApplicationKeys())
		})
	}
}

func TestNeedsApplicationKeys_Directories(t *testing.T) {
	const term = "wsget-test"

	home, first, second, empty := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()

	application := buildTerminfo(testMagic, applicationUp, testKeypadXmit)
	normal := buildTerminfo(testMagic, testNormalUp, testKeypadXmit)

	writeEntry(t, filepath.Join(home, ".terminfo"), "w", term, application)
	writeEntry(t, first, "w", term, normal)
	writeEntry(t, second, "w", term, application)

	tests := []struct {
		name     string
		terminfo string
		home     string
		dirs     string
		want     bool
	}{
		{name: "home comes before TERMINFO_DIRS", home: home, dirs: first, want: true},
		{name: "TERMINFO comes before home", terminfo: first, home: home},
		{name: "only TERMINFO is searched", terminfo: empty, home: home, dirs: second},
		{name: "first of TERMINFO_DIRS", home: empty, dirs: first + ":" + second},
		{name: "next of TERMINFO_DIRS", home: empty, dirs: empty + "::" + second, want: true},
		{name: "nowhere", home: empty, dirs: empty},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TERM", term)
			t.Setenv("TERMINFO", tt.terminfo)
			t.Setenv("HOME", tt.home)
			t.Setenv("TERMINFO_DIRS", tt.dirs)

			assert.Equal(t, tt.want, needsApplicationKeys())
		})
	}
}

func TestNeedsApplicationKeys_DirectoryBehindLink(t *testing.T) {
	const term = "wsget-test"

	root, links := t.TempDir(), t.TempDir()
	link := filepath.Join(links, "link")

	writeEntry(t, filepath.Join(root, "terminfo"), "w", term, buildTerminfo(testMagic, applicationUp, testKeypadXmit))
	require.NoError(t, os.Mkdir(filepath.Join(root, "target"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(root, "target"), link))

	t.Setenv("TERM", term)
	t.Setenv("TERMINFO", link+"/../terminfo")

	assert.True(t, needsApplicationKeys())
}

func TestParseTerminfo_CutShort(t *testing.T) {
	entry := buildTerminfo(testMagic, applicationUp, testKeypadXmit)

	for size := range len(entry) {
		info, err := parseTerminfo(entry[:size])
		if err != nil {
			assert.ErrorIs(t, err, errBadTerminfo)
			continue
		}

		// Only the values at the end of the entry are missing: reading them must not panic.
		assert.NotPanics(t, func() {
			_ = info.capability(keyUpCapability)
			_ = info.capability(keypadXmitCapability)
		})
	}

	_, err := parseTerminfo(entry)
	assert.NoError(t, err)
}
