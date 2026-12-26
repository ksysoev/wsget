package input

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
)

// The environment variables that lead to the terminfo entry of the terminal.
const (
	termEnv         = "TERM"
	terminfoEnv     = "TERMINFO"
	terminfoDirsEnv = "TERMINFO_DIRS"
	homeEnv         = "HOME"
)

const systemTerminfoDir = "/usr/share/terminfo"

// applicationUp is what a terminal sends for the Up key in application mode.
const applicationUp = "\x1bOA"

// The numbers of string capabilities in a terminfo entry, as in term.h of ncurses.
const (
	keyUpCapability      = 87 // kcuu1: what the Up key sends.
	keypadXmitCapability = 89 // smkx: what makes the terminal send the keys that the entry lists.
)

// errBadTerminfo is returned for a terminfo entry that is cut short or in a format that is not known.
var errBadTerminfo = errors.New("unknown terminfo format")

// builtinTerms are the terminals for which the keyboard package has its own keys and reads no terminfo entry.
var builtinTerms = []string{
	"Eterm", "screen", "xterm", "xterm-256color", "rxvt-unicode", "rxvt-256color", "linux",
}

// needsApplicationKeys tells whether the keyboard package knows the arrow keys of the current terminal only
// by what the terminal sends in application mode. The mode must stay off if the keyboard package expects the sequences
// of normal mode, as it does for xterm. The keyboard package does not tell what it expects, so this function finds it out
// from the same sources: the terminfo entry of the terminal, and the built-in keys if there is none.
func needsApplicationKeys() bool {
	term := os.Getenv(termEnv)
	if term == "" {
		return false
	}

	if slices.Contains(builtinTerms, term) {
		return builtinApplicationKeys(term)
	}

	entry, err := readTerminfo(term)
	if err != nil {
		return builtinApplicationKeys(term)
	}

	info, err := parseTerminfo(entry)
	if err != nil {
		return builtinApplicationKeys(term)
	}

	// An entry without the code for application mode does not promise that the terminal has the mode.
	return info.capability(keyUpCapability) == applicationUp &&
		strings.Contains(info.capability(keypadXmitCapability), applicationCursorKeys)
}

// builtinApplicationKeys is needsApplicationKeys for a terminal without a terminfo entry. The keyboard package then takes
// the first of its built-in terminals whose name is a part of term. Of them, only screen has the sequences
// of application mode, and it comes after the ones listed here.
func builtinApplicationKeys(term string) bool {
	for _, name := range []string{"xterm", "rxvt", "linux", "Eterm"} {
		if strings.Contains(term, name) {
			return false
		}
	}

	return strings.Contains(term, "screen")
}

// readTerminfo returns the compiled terminfo entry of term. It searches the same directories in the same order
// as the keyboard package, which differs from ncurses: a directory in TERMINFO is the only one searched.
func readTerminfo(term string) ([]byte, error) {
	if dir := os.Getenv(terminfoEnv); dir != "" {
		return readTerminfoFrom(dir, term)
	}

	var dirs []string

	if home := os.Getenv(homeEnv); home != "" {
		dirs = append(dirs, home+"/.terminfo")
	}

	if list := os.Getenv(terminfoDirsEnv); list != "" {
		for dir := range strings.SplitSeq(list, ":") {
			if dir == "" {
				dir = systemTerminfoDir
			}

			dirs = append(dirs, dir)
		}
	}

	dirs = append(dirs, "/lib/terminfo")

	for _, dir := range dirs {
		if entry, err := readTerminfoFrom(dir, term); err == nil {
			return entry, nil
		}
	}

	return readTerminfoFrom(systemTerminfoDir, term)
}

// readTerminfoFrom returns the entry of term in dir. The entries are in subdirectories named after the first
// character of the terminal, or after its hexadecimal code, as on macOS. The paths are not cleaned, as in the keyboard package:
// that would change where ".." after a symbolic link leads.
func readTerminfoFrom(dir, term string) ([]byte, error) {
	first := term[:1]

	entry, err := os.ReadFile(dir + "/" + first + "/" + term) //nolint:gosec // the user's own environment
	if err == nil {
		return entry, nil
	}

	return os.ReadFile(dir + "/" + hex.EncodeToString([]byte(first)) + "/" + term) //nolint:gosec // the user's own environment
}

// terminfo holds the string capabilities of a terminfo entry.
type terminfo struct {
	// offsets has two bytes for every capability: where its value starts in table.
	offsets []byte
	// table has the values, each with a zero byte at its end.
	table []byte
}

// parseTerminfo finds the string capabilities in a compiled terminfo entry, whose format is described in term(5).
// It returns errBadTerminfo if entry has another format or ends before the values of the capabilities.
func parseTerminfo(entry []byte) (terminfo, error) {
	const (
		headerSize = 12
		offsetSize = 2

		magic         = 0o432
		magicWideNums = 0o1036
	)

	if len(entry) < headerSize {
		return terminfo{}, errBadTerminfo
	}

	// The header: the magic number, the sizes of the names and the booleans in bytes, the counts of the numbers
	// and the strings, and the size of the string table.
	var header [headerSize / 2]int
	for i := range header {
		header[i] = int(binary.LittleEndian.Uint16(entry[2*i:]))
	}

	numberSize := 2

	switch header[0] {
	case magic:
	case magicWideNums:
		numberSize = 4
	default:
		return terminfo{}, errBadTerminfo
	}

	// The numbers start at an even position.
	names := header[1] + header[2]
	names += names % 2

	offsets := headerSize + names + numberSize*header[3]
	table := offsets + offsetSize*header[4]

	if table > len(entry) {
		return terminfo{}, errBadTerminfo
	}

	return terminfo{offsets: entry[offsets:table], table: entry[table:]}, nil
}

// capability returns the string capability with the given number, or "" if the entry does not have it.
func (t terminfo) capability(number int) string {
	if 2*number+2 > len(t.offsets) {
		return ""
	}

	// A capability that is absent has a negative offset, which is past the table as an unsigned number.
	offset := int(binary.LittleEndian.Uint16(t.offsets[2*number:]))
	if offset >= len(t.table) {
		return ""
	}

	value := t.table[offset:]
	if end := slices.Index(value, 0); end >= 0 {
		value = value[:end]
	}

	return string(value)
}
