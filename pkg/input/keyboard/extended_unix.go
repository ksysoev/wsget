//go:build !windows

package keyboard

import (
	"strconv"
	"strings"
)

// The modifiers of a key in an extended form. The number in the sequence is one more than their sum.
const (
	modAlt      = 2
	modCtrl     = 4
	modCapsLock = 64
	modNumLock  = 128
)

// ctrlKeys are the characters that wsget knows together with Ctrl.
const ctrlKeys = "bcdlrsuw"

// characterKey returns the key for a sequence that a terminal in an extended keyboard mode sends for a character with
// modifiers or for Esc. A program that crashed may leave such a mode on. The sequence is "ESC [ code ; modifiers u" in
// the kitty keyboard protocol and "ESC [ 27 ; modifiers ; code ~" in the modifyOtherKeys mode of xterm.
// It returns nil for any other sequence and for a key that wsget has no use for.
func characterKey(sequence []byte) *KeyEvent {
	params, last := splitSequence(sequence)

	var code, modifiers string

	switch {
	case last == 'u' && len(params) == 1:
		code = params[0]
	case last == 'u':
		// The text of the key may follow, which is of no interest here.
		code, modifiers = params[0], params[1]
	case last == '~' && len(params) == 3 && params[0] == "27":
		code, modifiers = params[2], params[1]
	default:
		return nil
	}

	char, ok := parseCode(code)
	if !ok {
		return nil
	}

	mods, pressed := parseModifiers(modifiers)
	if !pressed {
		return nil
	}

	// Without Shift in the modifiers, a capital letter is the work of Caps Lock.
	if char >= 'A' && char <= 'Z' {
		char += 'a' - 'A'
	}

	switch {
	case mods == 0 && char == rune(KeyEsc):
		return &KeyEvent{Key: KeyEsc}
	case mods == modCtrl && strings.ContainsRune(ctrlKeys, char):
		return &KeyEvent{Key: KeyCtrlA + Key(char-'a')} //nolint:gosec // ctrlKeys has only small letters
	case mods == modAlt && strings.ContainsRune(altKeys, char):
		return &KeyEvent{Key: KeyEsc, Rune: char}
	case mods == modAlt && (char == rune(KeyBackspace) || char == rune(KeyBackspace2)):
		// The editors know Alt+Backspace as Ctrl+W.
		return &KeyEvent{Key: KeyCtrlW}
	}

	return nil
}

// specialKey returns the key for a sequence of a special key that has modifiers, such as "ESC [ 1 ; 129 A" for Up with
// Num Lock on in the kitty keyboard protocol. It knows commonKeys without modifiers and altSequences, and returns nil
// for the others.
func specialKey(sequence []byte) *KeyEvent {
	params, last := splitSequence(sequence)
	if len(params) != 2 {
		return nil
	}

	mods, pressed := parseModifiers(params[1])
	if !pressed {
		return nil
	}

	number := params[0]

	switch mods {
	case 0:
		if last != '~' {
			if number != "1" {
				return nil
			}

			// The number is there only because the modifiers follow it.
			number = ""
		}

		if key, ok := commonKeys[string(csiStart)+number+string(last)]; ok {
			return &KeyEvent{Key: key}
		}
	case modAlt:
		if event, ok := altSequences[string(csiStart)+number+";3"+string(last)]; ok {
			return &event
		}
	}

	return nil
}

// splitSequence returns the parameters and the last byte of a sequence that starts with Esc and csiStart. It returns
// no parameters for anything else.
func splitSequence(sequence []byte) (params []string, last byte) {
	const minSize = 3

	if len(sequence) < minSize || sequence[1] != csiStart {
		return nil, 0
	}

	end := len(sequence) - 1

	return strings.Split(string(sequence[2:end]), ";"), sequence[end]
}

// parseCode returns the character of a key. The kitty keyboard protocol may add the character with Shift and the one
// at the same place of a Latin keyboard, such as "1089::99" for the key C with a Russian layout. The last one counts if
// the layout is not Latin.
func parseCode(param string) (char rune, ok bool) {
	const maxASCII = 0x7F

	codes := strings.Split(param, ":")

	code, err := strconv.ParseInt(codes[0], 10, 32)
	if err != nil {
		return 0, false
	}

	if code > maxASCII && len(codes) == 3 {
		code, err = strconv.ParseInt(codes[2], 10, 32)
		if err != nil {
			return 0, false
		}
	}

	return rune(code), true
}

// parseModifiers returns the pressed modifiers without the locks, which make no difference. The result pressed is
// false if the key is released, or if param is not valid. The kitty keyboard protocol adds the type of the event to
// the modifiers: 1 for a press, 2 for a repeat and 3 for a release.
func parseModifiers(param string) (mods int, pressed bool) {
	number, event, _ := strings.Cut(param, ":")
	if event != "" && event != "1" && event != "2" {
		return 0, false
	}

	if number == "" {
		return 0, true
	}

	sum, err := strconv.Atoi(number)
	if err != nil || sum < 1 {
		return 0, false
	}

	return (sum - 1) &^ (modCapsLock | modNumLock), true
}
