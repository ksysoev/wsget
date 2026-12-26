//go:build !windows

// This file is imported from https://github.com/nsf/termbox-go
// Last update: 2020-04-30

// This file contains a simple and incomplete implementation of the terminfo
// database. Information was taken from the ncurses manpages term(5) and
// terminfo(5). Currently, only the string capabilities for special keys and for
// functions without parameters are actually used. Colors are still done with
// ANSI escape sequences. Other special features that are not (yet?) supported
// are reading from ~/.terminfo, the TERMINFO_DIRS variable, Berkeley database
// format and extended capabilities.

package keyboard

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"strings"
)

const (
	tiHeaderLength = 12
)

// The keys of the built-in terminals, from KeyF1 on in the order of the constants.
//
//nolint:goconst // names would make the tables harder to read
var (
	etermKeys = []string{
		"\x1b[11~", "\x1b[12~", "\x1b[13~", "\x1b[14~", "\x1b[15~", "\x1b[17~", "\x1b[18~", "\x1b[19~", "\x1b[20~", "\x1b[21~", "\x1b[23~", "\x1b[24~", "\x1b[2~", "\x1b[3~", "\x1b[7~", "\x1b[8~", "\x1b[5~", "\x1b[6~", "\x1b[A", "\x1b[B", "\x1b[D", "\x1b[C",
	}
	screenKeys = []string{
		"\x1bOP", "\x1bOQ", "\x1bOR", "\x1bOS", "\x1b[15~", "\x1b[17~", "\x1b[18~", "\x1b[19~", "\x1b[20~", "\x1b[21~", "\x1b[23~", "\x1b[24~", "\x1b[2~", "\x1b[3~", "\x1b[1~", "\x1b[4~", "\x1b[5~", "\x1b[6~", "\x1bOA", "\x1bOB", "\x1bOD", "\x1bOC",
	}
	xtermKeys = []string{
		"\x1bOP", "\x1bOQ", "\x1bOR", "\x1bOS", "\x1b[15~", "\x1b[17~", "\x1b[18~", "\x1b[19~", "\x1b[20~", "\x1b[21~", "\x1b[23~", "\x1b[24~", "\x1b[2~", "\x1b[3~", "\x1b[H", "\x1b[F", "\x1b[5~", "\x1b[6~", "\x1b[A", "\x1b[B", "\x1b[D", "\x1b[C",
	}
	rxvtKeys = []string{
		"\x1b[11~", "\x1b[12~", "\x1b[13~", "\x1b[14~", "\x1b[15~", "\x1b[17~", "\x1b[18~", "\x1b[19~", "\x1b[20~", "\x1b[21~", "\x1b[23~", "\x1b[24~", "\x1b[2~", "\x1b[3~", "\x1b[7~", "\x1b[8~", "\x1b[5~", "\x1b[6~", "\x1b[A", "\x1b[B", "\x1b[D", "\x1b[C",
	}
	linuxKeys = []string{
		"\x1b[[A", "\x1b[[B", "\x1b[[C", "\x1b[[D", "\x1b[[E", "\x1b[17~", "\x1b[18~", "\x1b[19~", "\x1b[20~", "\x1b[21~", "\x1b[23~", "\x1b[24~", "\x1b[2~", "\x1b[3~", "\x1b[1~", "\x1b[4~", "\x1b[5~", "\x1b[6~", "\x1b[A", "\x1b[B", "\x1b[D", "\x1b[C",
	}

	terms = []struct {
		name string
		keys []string
	}{
		{"Eterm", etermKeys},
		{"screen", screenKeys},
		{"xterm", xtermKeys},
		{"xterm-256color", xtermKeys},
		{"rxvt-unicode", rxvtKeys},
		{"rxvt-256color", rxvtKeys},
		{"linux", linuxKeys},
	}
)

func loadTerminfo() ([]byte, error) {
	var (
		data []byte
		err  error
	)

	term := os.Getenv("TERM")
	if term == "" {
		return nil, errors.New("terminfo: TERM not set")
	}
	// Check if is a builtin terminal
	for _, t := range terms {
		if t.name == term {
			return nil, errors.New("use built in")
		}
	}

	// The following behaviour follows the one described in terminfo(5) as
	// distributed by ncurses.

	terminfo := os.Getenv("TERMINFO")
	if terminfo != "" {
		// if TERMINFO is set, no other directory should be searched
		return tiTryPath(terminfo)
	}

	// next, consider ~/.terminfo
	home := os.Getenv("HOME")
	if home != "" {
		data, err = tiTryPath(home + "/.terminfo")
		if err == nil {
			return data, nil
		}
	}

	// next, TERMINFO_DIRS
	dirs := os.Getenv("TERMINFO_DIRS")
	if dirs != "" {
		for _, dir := range strings.Split(dirs, ":") {
			if dir == "" {
				// "" -> "/usr/share/terminfo"
				dir = "/usr/share/terminfo"
			}

			data, err = tiTryPath(dir)
			if err == nil {
				return data, nil
			}
		}
	}

	// next, /lib/terminfo
	data, err = tiTryPath("/lib/terminfo")
	if err == nil {
		return data, nil
	}

	// fall back to /usr/share/terminfo
	return tiTryPath("/usr/share/terminfo")
}

func tiTryPath(path string) (data []byte, err error) {
	// loadTerminfo already made sure it is set
	term := os.Getenv("TERM")

	// first try, the typical *nix path
	terminfo := path + "/" + term[0:1] + "/" + term

	data, err = os.ReadFile(terminfo) //nolint:gosec // the user's own environment
	if err == nil {
		return data, nil
	}

	// fallback to darwin specific dirs structure
	terminfo = path + "/" + hex.EncodeToString([]byte(term[:1])) + "/" + term

	return os.ReadFile(terminfo) //nolint:gosec // the user's own environment
}

// setupTermBuiltin takes the built-in keys of the terminal in TERM, or of one with a similar name.
// It returns ErrNoTerminfo if there are none.
func setupTermBuiltin() error {
	name := os.Getenv("TERM")
	if name == "" {
		return errors.New("terminfo: TERM environment variable not set")
	}

	for _, t := range terms {
		if t.name == name {
			keys = t.keys
			return nil
		}
	}

	compatTable := []struct {
		partial string
		keys    []string
	}{
		{"xterm", xtermKeys},
		{"xterm-256color", xtermKeys},
		{"rxvt", rxvtKeys},
		{"rxvt-unicode", rxvtKeys},
		{"rxvt-256color", rxvtKeys},
		{"linux", linuxKeys},
		{"Eterm", etermKeys},
		{"screen", screenKeys},
		// let's assume that 'cygwin' is xterm compatible
		{"cygwin", xtermKeys},
		{"st", xtermKeys},
	}

	// try compatibility variants
	for _, it := range compatTable {
		if strings.Contains(name, it.partial) {
			keys = it.keys
			return nil
		}
	}

	return ErrNoTerminfo
}

func setupTerm() (err error) {
	var (
		data                   []byte
		header                 [6]int16
		strOffset, tableOffset int16
	)

	data, err = loadTerminfo()
	if err != nil {
		return setupTermBuiltin()
	}

	rd := bytes.NewReader(data)
	// 0: magic number, 1: size of names section, 2: size of boolean section, 3:
	// size of numbers section (in integers), 4: size of the strings section (in
	// integers), 5: size of the string table

	err = binary.Read(rd, binary.LittleEndian, header[:])
	if err != nil {
		return err
	}

	if header[0] != 542 && header[0] != 282 {
		err = setupTermBuiltin()
		if errors.Is(err, ErrNoTerminfo) {
			// There is an entry, so it must not be reported as missing.
			return errors.New("terminfo: the entry has an unknown format")
		}

		return err
	}

	numberSecLen := int16(2)
	if header[0] == 542 { // doc says it should be octal 0542, but what I see it terminfo files is 542, learn to program please... thank you..
		numberSecLen = 4
	}

	if (header[1]+header[2])%2 != 0 {
		// old quirk to align everything on word boundaries
		header[2]++
	}

	strOffset = tiHeaderLength + header[1] + header[2] + numberSecLen*header[3]
	tableOffset = strOffset + 2*header[4]

	keys = make([]string, 0xFFFF-keyMin)
	for i := range keys {
		keys[i], err = tiReadString(rd, strOffset+2*tiKeys[i], tableOffset)
		if err != nil {
			return err
		}
	}

	return nil
}

func tiReadString(rd *bytes.Reader, strOff, table int16) (string, error) {
	var off int16

	_, err := rd.Seek(int64(strOff), 0)
	if err != nil {
		return "", err
	}

	err = binary.Read(rd, binary.LittleEndian, &off)
	if err != nil {
		return "", err
	}

	_, err = rd.Seek(int64(table+off), 0)
	if err != nil {
		return "", err
	}

	var bs []byte

	for {
		b, err := rd.ReadByte()
		if err != nil {
			return "", err
		}

		if b == byte(0x00) {
			break
		}

		bs = append(bs, b)
	}

	return string(bs), nil
}

// "Maps" special keys constants from termbox.go to the number of the respective
// string capability in the terminfo file. Taken from (ncurses) term.h.
var tiKeys = []int16{
	66, 68 /* apparently not a typo; 67 is F10 for whatever reason */, 69, 70,
	71, 72, 73, 74, 75, 67, 216, 217, 77, 59, 76, 164, 82, 81, 87, 61, 79, 83,
}
