//go:build !windows

package keyboard

import (
	"strings"
	"time"
	"unicode/utf8"
)

// sequenceGap is how long the rest of a key may take to arrive after its first part.
// A lone Esc is reported only after it, so it must be too short to notice.
const sequenceGap = 50 * time.Millisecond

// The bytes that the sequences of special keys are made of.
const (
	escByte = '\x1b'
	// csiStart and ss3Start follow Esc, such as in "ESC [ A" and "ESC O A" for Up.
	csiStart = '['
	ss3Start = 'O'
	// stringEnd ends a reply of the terminal, such as "ESC ] 11 ; ... BEL" for its color. It may also be "ESC \\".
	stringEnd = '\a'
)

// stringStarts are the characters after Esc that start a reply of the terminal, whose length is not limited.
const stringStarts = "]P_"

// altKeys are the characters that wsget knows together with Alt, which a terminal sends as Esc before them.
const altKeys = "bdf"

// commonKeys are the special keys by what terminals send for them after Esc, whatever TERM is. The terminal may not
// match TERM: tmux, for example, always sends "ESC [ 1 ~" for Home.
var commonKeys = map[string]Key{
	"[A": KeyArrowUp, "OA": KeyArrowUp,
	"[B": KeyArrowDown, "OB": KeyArrowDown,
	"[C": KeyArrowRight, "OC": KeyArrowRight,
	"[D": KeyArrowLeft, "OD": KeyArrowLeft,
	"[H": KeyHome, "OH": KeyHome, "[1~": KeyHome, "[7~": KeyHome,
	"[F": KeyEnd, "OF": KeyEnd, "[4~": KeyEnd, "[8~": KeyEnd,
	"[2~": KeyInsert,
	"[3~": KeyDelete,
	"[5~": KeyPgup,
	"[6~": KeyPgdn,
	"OP":  KeyF1, "[11~": KeyF1,
	"OQ": KeyF2, "[12~": KeyF2,
	"OR": KeyF3, "[13~": KeyF3,
	"OS": KeyF4, "[14~": KeyF4,
	"[15~": KeyF5,
	"[17~": KeyF6,
	"[18~": KeyF7,
	"[19~": KeyF8,
	"[20~": KeyF9,
	"[21~": KeyF10,
	"[23~": KeyF11,
	"[24~": KeyF12,
}

// altSequences are the special keys together with Alt that wsget has a use for, by what terminals send for them after
// Esc. They are reported as the shortcuts that other terminals send for the same keys: Ctrl+W, or Alt with one of
// altKeys. Pressing Esc and then the key at once sends the same bytes as some of them, so it counts as Alt too.
var altSequences = map[string]KeyEvent{
	// Alt+Backspace. Backspace sends one of these two bytes.
	"\x7f": {Key: KeyCtrlW},
	"\b":   {Key: KeyCtrlW},
	// Alt+Left. The last form is for a terminal whose arrow keys are in application mode.
	"[1;3D":                {Key: KeyEsc, Rune: 'b'},
	string(escByte) + "[D": {Key: KeyEsc, Rune: 'b'},
	string(escByte) + "OD": {Key: KeyEsc, Rune: 'b'},
	// Alt+Right, in the same forms.
	"[1;3C":                {Key: KeyEsc, Rune: 'f'},
	string(escByte) + "[C": {Key: KeyEsc, Rune: 'f'},
	string(escByte) + "OC": {Key: KeyEsc, Rune: 'f'},
	// Alt+Delete.
	"[3;3~":                 {Key: KeyEsc, Rune: 'd'},
	string(escByte) + "[3~": {Key: KeyEsc, Rune: 'd'},
}

// parser finds the pressed keys in the bytes that a terminal sends. The result does not depend on how the bytes
// are split into reads: the parser keeps the start of a key until the rest arrives. Create it with newParser.
type parser struct {
	// keys are the events for the special keys, alone or with Alt, by what the terminal sends for them.
	keys map[string]KeyEvent
	// buf has the bytes that are not reported yet.
	buf []byte
}

// newParser creates a parser that knows commonKeys, altSequences and the keys of the current terminal. In terminalKeys,
// the sequence at index i belongs to the key KeyF1 - i. The terminal's own keys win if both have the same sequence.
func newParser(terminalKeys []string) *parser {
	known := make(map[string]KeyEvent, len(commonKeys)+len(altSequences)+len(terminalKeys))

	for sequence, key := range commonKeys {
		known[string(escByte)+sequence] = KeyEvent{Key: key}
	}

	for sequence, event := range altSequences {
		known[string(escByte)+sequence] = event
	}

	// If two keys send the same, the first one is reported, as in the original library.
	for i := len(terminalKeys) - 1; i >= 0; i-- {
		// A key that the terminal does not have may be empty or have any bytes. Esc itself is not a sequence.
		if sequence := terminalKeys[i]; len(sequence) > 1 && sequence[0] == escByte {
			known[sequence] = KeyEvent{Key: KeyF1 - Key(i)} //nolint:gosec // there are 22 keys
		}
	}

	return &parser{keys: known}
}

// feed takes the next bytes from the terminal and returns the keys that are complete, in order.
// If the last bytes may be only a part of a key, it keeps them: then pending returns true.
func (p *parser) feed(data []byte) []KeyEvent {
	p.buf = append(p.buf, data...)

	return p.parse(false)
}

// flush returns the keys in the bytes that feed has kept. Call it when the rest does not arrive in time.
func (p *parser) flush() []KeyEvent {
	return p.parse(true)
}

// pending tells whether the parser keeps the start of a sequence, which flush would report as something else.
func (p *parser) pending() bool {
	return len(p.buf) > 0 && p.buf[0] == escByte
}

// parse reports the keys at the start of the kept bytes and removes them. If final is true, no more bytes belong to
// a sequence that is not complete.
func (p *parser) parse(final bool) []KeyEvent {
	var events []KeyEvent

	rest := p.buf

	for len(rest) > 0 {
		event, size := p.next(rest, final)
		if size == 0 {
			break
		}

		rest = rest[size:]

		if event != nil {
			events = append(events, *event)
		}
	}

	p.buf = append(p.buf[:0], rest...)

	return events
}

// next returns the key at the start of buf, which must not be empty, and how many bytes it has. The size is zero if
// more bytes are needed. The event is nil for bytes that must be skipped, such as a key that wsget has no use for.
func (p *parser) next(buf []byte, final bool) (event *KeyEvent, size int) {
	if buf[0] == escByte {
		return p.nextSequence(buf, final)
	}

	if Key(buf[0]) <= KeySpace || Key(buf[0]) == KeyBackspace2 {
		return &KeyEvent{Key: Key(buf[0])}, 1
	}

	if !utf8.FullRune(buf) {
		return nil, 0
	}

	r, size := utf8.DecodeRune(buf)
	if r == utf8.RuneError && size == 1 {
		return nil, 1
	}

	return &KeyEvent{Rune: r}, size
}

// nextSequence is next for bytes that start with Esc.
func (p *parser) nextSequence(buf []byte, final bool) (event *KeyEvent, size int) {
	known, size, partial := p.lookup(buf)

	switch {
	case partial && !final:
		return nil, 0
	case size > 0:
		return &known, size
	case len(buf) == 1:
		return &KeyEvent{Key: KeyEsc}, 1
	}

	switch second := buf[1]; {
	case second == csiStart || second == ss3Start:
		size, partial = unknownSequence(buf)
		if partial && !final {
			return nil, 0
		}

		if event = characterKey(buf[:size]); event == nil {
			event = specialKey(buf[:size])
		}

		return event, size
	case strings.IndexByte(stringStarts, second) >= 0:
		size, partial = terminalReply(buf)
		if partial && !final {
			return nil, 0
		}

		return nil, size
	case second == escByte:
		return nextAfterTwoEsc(buf, final)
	case Key(second) == KeyCtrlC || Key(second) == KeyCtrlD:
		// The keys that end the session must not be lost, so this is not Alt with a key that wsget does not know.
		return &KeyEvent{Key: KeyEsc}, 1
	case strings.IndexByte(altKeys, second) >= 0:
		return &KeyEvent{Key: KeyEsc, Rune: rune(second)}, 2
	case !utf8.FullRune(buf[1:]) && !final:
		return nil, 0
	}

	// Alt with a character or a key that has no use together with it.
	_, size = utf8.DecodeRune(buf[1:])

	return nil, 1 + size
}

// lookup finds the longest known key that buf starts with, and returns a zero size if there is none.
// The result partial is true if buf is too short to tell, because it is the start of a longer known key.
func (p *parser) lookup(buf []byte) (event KeyEvent, size int, partial bool) {
	for sequence, e := range p.keys {
		switch {
		case len(sequence) > len(buf):
			partial = partial || strings.HasPrefix(sequence, string(buf))
		case len(sequence) > size && string(buf[:len(sequence)]) == sequence:
			event, size = e, len(sequence)
		}
	}

	return event, size, partial
}

// nextAfterTwoEsc is next for bytes that start with Esc twice. Some terminals send a special key together with Alt
// like that, such as "ESC ESC [ A" for Alt+Up. Those that wsget has a use for are in altSequences, so lookup has found
// them already, and the others are skipped. Otherwise it is Esc pressed twice, or before a key in an extended form, which
// has Alt in its modifiers.
func nextAfterTwoEsc(buf []byte, final bool) (event *KeyEvent, size int) {
	if len(buf) == 2 {
		if final {
			return &KeyEvent{Key: KeyEsc}, 1
		}

		return nil, 0
	}

	if buf[2] != csiStart && buf[2] != ss3Start {
		return &KeyEvent{Key: KeyEsc}, 1
	}

	size, partial := unknownSequence(buf[1:])
	if partial && !final {
		return nil, 0
	}

	if characterKey(buf[1:1+size]) != nil {
		return &KeyEvent{Key: KeyEsc}, 1
	}

	return nil, 1 + size
}

// unknownSequence returns the size of the special key at the start of buf, which starts with Esc and csiStart or
// ss3Start. If the key is not complete, partial is true. Then, and if something else follows, the size is that of
// Alt with the character after Esc: the bytes after it may be typed.
func unknownSequence(buf []byte) (size int, partial bool) {
	const altSize = 2

	// The Linux console sends "ESC [ [ A" for F1.
	if len(buf) > altSize && buf[1] == csiStart && buf[altSize] == csiStart {
		if len(buf) == altSize+1 {
			return altSize, true
		}

		if isLetter(buf[altSize+1]) {
			return altSize + 2, false
		}

		return altSize, false
	}

	// Without the newer format for it, a terminal sends a mouse click as "ESC [ M" and three more bytes.
	if len(buf) > altSize && buf[1] == csiStart && buf[altSize] == 'M' {
		const mouseSize = altSize + 4

		if len(buf) < mouseSize {
			return altSize + 1, true
		}

		return mouseSize, false
	}

	// Replies of the terminal, such as "ESC [ ? 2026 ; 2 $ y", have one of "<=>?" first and may have punctuation
	// before the last byte.
	isReply := len(buf) > altSize && buf[altSize] >= '<' && buf[altSize] <= '?'

	for i := altSize; i < len(buf); i++ {
		switch b := buf[i]; {
		case isReply && b >= ' ' && b <= '/':
		case b >= '0' && b <= '?':
			// Digits, and the punctuation next to them in ASCII, are the parameters of a key.
		case b >= '@' && b <= '~', b == '$' && i > altSize:
			// The last byte of a key. The dollar sign is what rxvt sends at the end of a key with Shift.
			return i + 1, false
		default:
			return altSize, false
		}
	}

	return altSize, true
}

// terminalReply returns the size of the reply at the start of buf, which starts with Esc and one of stringStarts.
// If its end is missing, partial is true. Then, and if it is not a reply, the size is that of Alt with a character.
func terminalReply(buf []byte) (size int, partial bool) {
	const altSize = 2

	for i := altSize; i < len(buf); i++ {
		switch b := buf[i]; {
		case b == stringEnd:
			return i + 1, false
		case b == escByte && i+1 == len(buf):
			return altSize, true
		case b == escByte && buf[i+1] == '\\':
			return i + 2, false
		case b < ' ':
			return altSize, false
		}
	}

	return altSize, true
}

// isLetter reports whether b is an ASCII letter.
func isLetter(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

// produceEvents sends the keys in the bytes from input to output, until it can receive from quit. A key that arrives
// in parts is sent as one key, so Esc waits for a moment for what may follow it.
func produceEvents(p *parser, input <-chan inputEvent, quit <-chan bool, output chan<- KeyEvent) {
	// gap fires when the rest of a key is late. It is nil while the parser keeps no part of a sequence.
	var gap <-chan time.Time

	for {
		var events []KeyEvent

		select {
		case <-quit:
			return
		case in := <-input:
			events = readEvents(p, in)
		case <-gap:
			events = lateEvents(p, input)
		}

		for _, event := range events {
			select {
			case <-quit:
				return
			case output <- event:
			}
		}

		gap = nil
		if p.pending() {
			gap = time.After(sequenceGap)
		}
	}
}

// readEvents returns the events for one read from the terminal.
func readEvents(p *parser, in inputEvent) []KeyEvent {
	if in.err != nil {
		return []KeyEvent{{Err: in.err}}
	}

	return p.feed(in.data)
}

// lateEvents returns the events to send when the time for the rest of a key is over. On a busy machine the rest may
// have arrived all the same, and then it still belongs to the key.
func lateEvents(p *parser, input <-chan inputEvent) []KeyEvent {
	select {
	case in := <-input:
		return readEvents(p, in)
	default:
		return p.flush()
	}
}
