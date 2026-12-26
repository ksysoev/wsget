package input

import (
	"strings"

	"github.com/eiannone/keyboard"
	"github.com/ksysoev/wsget/pkg/core"
)

// The characters after Esc that start the sequence of a special key, such as "ESC [ A" and "ESC O A" for Up.
const (
	csiStart = '['
	ss3Start = 'O'
)

// altKeys are the characters that the editors know together with Alt, which a terminal sends as Esc before them.
const altKeys = "bdf"

// sequenceKeys are the special keys by what a terminal sends for them after Esc.
var sequenceKeys = map[string]core.Key{
	"[A": core.KeyArrowUp, "OA": core.KeyArrowUp,
	"[B": core.KeyArrowDown, "OB": core.KeyArrowDown,
	"[C": core.KeyArrowRight, "OC": core.KeyArrowRight,
	"[D": core.KeyArrowLeft, "OD": core.KeyArrowLeft,
	"[H": core.KeyHome, "OH": core.KeyHome, "[1~": core.KeyHome, "[7~": core.KeyHome,
	"[F": core.KeyEnd, "OF": core.KeyEnd, "[4~": core.KeyEnd, "[8~": core.KeyEnd,
	"[3~": core.KeyDelete,

	// wsget has no use for the keys below, but they must not count as Esc.
	"[2~": core.Key(keyboard.KeyInsert),
	"[5~": core.Key(keyboard.KeyPgup),
	"[6~": core.Key(keyboard.KeyPgdn),
	"OP":  core.Key(keyboard.KeyF1), "[11~": core.Key(keyboard.KeyF1),
	"OQ": core.Key(keyboard.KeyF2), "[12~": core.Key(keyboard.KeyF2),
	"OR": core.Key(keyboard.KeyF3), "[13~": core.Key(keyboard.KeyF3),
	"OS": core.Key(keyboard.KeyF4), "[14~": core.Key(keyboard.KeyF4),
	"[15~": core.Key(keyboard.KeyF5),
	"[17~": core.Key(keyboard.KeyF6),
	"[18~": core.Key(keyboard.KeyF7),
	"[19~": core.Key(keyboard.KeyF8),
	"[20~": core.Key(keyboard.KeyF9),
	"[21~": core.Key(keyboard.KeyF10),
	"[23~": core.Key(keyboard.KeyF11),
	"[24~": core.Key(keyboard.KeyF12),
}

// sequenceJoiner puts together the special keys that the keyboard library read in parts.
// A terminal sends several bytes for such a key, and they may arrive one by one. The library does not wait for
// the rest: if it reads "ESC O" and then "B", it reports Esc with the rune O and the rune B, not the Down key.
// The zero value is ready to use.
type sequenceJoiner struct {
	// held are the events that may be the start of a special key.
	held []core.KeyEvent
}

// next takes an event from the library and returns the events that are complete, in order. It returns none
// if the event may be a part of a special key: then pending returns true until the rest arrives or flush is called.
func (j *sequenceJoiner) next(event core.KeyEvent) []core.KeyEvent {
	if !j.pending() {
		if !startsSequence(event) {
			return []core.KeyEvent{event}
		}

		j.held = append(j.held, event)

		return nil
	}

	sequence := append(j.sequence(), event.Rune)

	switch {
	case event.Key != 0 || !continuesSequence(sequence):
		return append(j.flush(), j.next(event)...)
	case isPartial(sequence):
		j.held = append(j.held, event)

		return nil
	}

	j.held = nil

	if key, ok := sequenceKeys[string(sequence)]; ok {
		return []core.KeyEvent{{Key: key}}
	}

	// The library reports the same for Alt with a character, and for an unknown sequence that it read at once.
	return []core.KeyEvent{{Key: core.KeyEsc, Rune: sequence[0]}}
}

// pending tells whether next keeps events that may be the start of a special key.
func (j *sequenceJoiner) pending() bool {
	return len(j.held) > 0
}

// flush returns the kept events as they are: what followed them, if anything, does not belong to the same key.
func (j *sequenceJoiner) flush() []core.KeyEvent {
	events := j.held
	j.held = nil

	return events
}

// sequence returns the characters of the kept events, without the Esc they start with.
func (j *sequenceJoiner) sequence() []rune {
	var sequence []rune

	for _, event := range j.held {
		if event.Rune != 0 {
			sequence = append(sequence, event.Rune)
		}
	}

	return sequence
}

// startsSequence tells whether more characters may follow event as a part of the same key.
func startsSequence(event core.KeyEvent) bool {
	return event.Key == core.KeyEsc && (event.Rune == 0 || event.Rune == csiStart || event.Rune == ss3Start)
}

// continuesSequence tells whether the last of sequence, the characters after Esc, belongs to the same key as the ones
// before it. Any other character was typed after the key: the library also reports a whole unknown sequence
// as Esc with its first character, and nothing follows that one.
func continuesSequence(sequence []rune) bool {
	last := sequence[len(sequence)-1]

	if len(sequence) == 1 {
		return isPartial(sequence) || strings.ContainsRune(altKeys, last)
	}

	if _, ok := sequenceKeys[string(sequence)]; ok || isPartial(sequence) || last == '~' {
		return true
	}

	// A letter ends an unknown key only after parameters. Without them, it is more likely to be typed.
	return len(sequence) > 2 && last >= 'A' && last <= 'Z'
}

// isPartial tells whether sequence, the characters after Esc, needs more of them to be a key.
func isPartial(sequence []rune) bool {
	last := sequence[len(sequence)-1]

	if len(sequence) == 1 {
		return last == csiStart || last == ss3Start
	}

	// Digits, and the punctuation next to them in ASCII, are the parameters of a key.
	return sequence[0] == csiStart && last >= '0' && last <= '?'
}
