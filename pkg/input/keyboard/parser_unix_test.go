//go:build !windows

package keyboard

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

func char(r rune) KeyEvent { return KeyEvent{Rune: r} }

func press(key Key) KeyEvent { return KeyEvent{Key: key} }

func alt(r rune) KeyEvent { return KeyEvent{Key: KeyEsc, Rune: r} }

// The events for the shortcuts that edit by word.
var (
	altBackspace = press(KeyCtrlW)
	altLeft      = alt('b')
	altRight     = alt('f')
	altDelete    = alt('d')
)

// repeat returns event count times.
func repeat(event KeyEvent, count int) []KeyEvent {
	events := make([]KeyEvent, count)
	for i := range events {
		events[i] = event
	}

	return events
}

// parseParts gives parts to a new parser one after another, and then lets the time for the rest run out.
func parseParts(terminalKeys []string, parts ...string) []KeyEvent {
	p := newParser(terminalKeys)

	var events []KeyEvent
	for _, part := range parts {
		events = append(events, p.feed([]byte(part))...)
	}

	return append(events, p.flush()...)
}

// TestParser checks what a terminal sends at once, and the same bytes cut in two at every place and one by one.
func TestParser(t *testing.T) {
	esc := press(KeyEsc)

	tests := []struct {
		name string
		in   string
		want []KeyEvent
	}{
		{name: "nothing"},
		{name: "characters", in: "aя世😀", want: []KeyEvent{char('a'), char('я'), char('世'), char('😀')}},
		{name: "control keys", in: "\r\x03\x7f \t", want: []KeyEvent{
			press(KeyEnter), press(KeyCtrlC), press(KeyBackspace2), press(KeySpace), press(KeyTab),
		}},
		{name: "invalid bytes", in: "a\xffb\xe4c", want: []KeyEvent{char('a'), char('b'), char('c')}},
		{name: "replacement character", in: "\uFFFDa", want: []KeyEvent{char('\uFFFD'), char('a')}},

		{name: "Esc", in: "\x1b", want: []KeyEvent{esc}},
		{name: "Esc after a character", in: "a\x1b", want: []KeyEvent{char('a'), esc}},
		{name: "Esc twice", in: "\x1b\x1b", want: []KeyEvent{esc, esc}},
		{name: "Esc and Alt+B", in: "\x1b\x1bb", want: []KeyEvent{esc, alt('b')}},
		{name: "Esc and Ctrl+C", in: "\x1b\x03", want: []KeyEvent{esc, press(KeyCtrlC)}},

		{name: "Esc and Ctrl+D", in: "\x1b\x04", want: []KeyEvent{esc, press(KeyCtrlD)}},

		{name: "Alt shortcuts", in: "\x1bb\x1bd\x1bf", want: []KeyEvent{alt('b'), alt('d'), alt('f')}},
		{name: "character after Alt+B", in: "\x1bb\x1bb\x1bb\x1bbX", want: append(repeat(alt('b'), 4), char('X'))},
		{name: "Enter after Alt+B", in: "\x1bb\r", want: []KeyEvent{alt('b'), press(KeyEnter)}},
		{name: "Ctrl+C after Alt+B", in: "\x1bb\x03", want: []KeyEvent{alt('b'), press(KeyCtrlC)}},
		{name: "arrow after Alt+B", in: "\x1bb\x1b[A", want: []KeyEvent{alt('b'), press(KeyArrowUp)}},
		{name: "long burst of Alt+B", in: strings.Repeat("\x1bb", 100), want: repeat(alt('b'), 100)},

		{name: "Alt with another character", in: "\x1bxa", want: []KeyEvent{char('a')}},
		{name: "Alt with a character of two bytes", in: "\x1bяa", want: []KeyEvent{char('a')}},
		{name: "Alt+Enter", in: "\x1b\ra", want: []KeyEvent{char('a')}},
		{name: "Backspace after Alt+[", in: "\x1b[\x7f", want: []KeyEvent{press(KeyBackspace2)}},
		{name: "Alt+[", in: "\x1b["},
		{name: "Alt+O", in: "\x1bO"},
		{name: "Enter after Alt+[", in: "\x1b[\r", want: []KeyEvent{press(KeyEnter)}},
		{name: "Ctrl+C after Alt+O", in: "\x1bO\x03", want: []KeyEvent{press(KeyCtrlC)}},
		{name: "Up after Alt+[", in: "\x1b[\x1b[A", want: []KeyEvent{press(KeyArrowUp)}},
		{name: "digits after Alt+[", in: "\x1b[12\r", want: []KeyEvent{char('1'), char('2'), press(KeyEnter)}},
		{name: "space after Alt+[", in: "\x1b[ a", want: []KeyEvent{press(KeySpace), char('a')}},

		{name: "Shift+Tab", in: "\x1b[Z"},
		{name: "arrow letter after Shift+Tab", in: "\x1b[ZA", want: []KeyEvent{char('A')}},
		{name: "Home letter after Shift+Tab", in: "\x1b[ZH", want: []KeyEvent{char('H')}},
		{name: "Enter after Shift+Tab", in: "\x1b[Z\r", want: []KeyEvent{press(KeyEnter)}},
		{name: "Shift+Tab twice", in: "\x1b[Z\x1b[Za", want: []KeyEvent{char('a')}},
		{name: "Ctrl+Left", in: "\x1b[1;5Da", want: []KeyEvent{char('a')}},
		{name: "Ctrl+Delete", in: "\x1b[3;5~a", want: []KeyEvent{char('a')}},
		{name: "Shift+Delete in rxvt", in: "\x1b[3$a", want: []KeyEvent{char('a')}},
		{name: "Ctrl+Up in rxvt", in: "\x1bOaa", want: []KeyEvent{char('a')}},
		{name: "F13", in: "\x1b[25~a", want: []KeyEvent{char('a')}},
		{name: "Alt+Up as Esc and Up", in: "\x1b\x1b[Aa", want: []KeyEvent{char('a')}},
		{name: "Alt+Up in application mode", in: "\x1b\x1bOAa", want: []KeyEvent{char('a')}},
		{name: "Alt+Home as Esc and Home", in: "\x1b\x1b[1~a", want: []KeyEvent{char('a')}},
		{name: "Alt+Up", in: "\x1b[1;3Aa", want: []KeyEvent{char('a')}},
		{name: "Alt+Shift+Left", in: "\x1b[1;4Da", want: []KeyEvent{char('a')}},
		{name: "Ctrl+Right", in: "\x1b[1;5Ca", want: []KeyEvent{char('a')}},
		{name: "Alt+Insert", in: "\x1b[2;3~a", want: []KeyEvent{char('a')}},
		{name: "Esc and Alt+Backspace", in: "\x1b\x1b\x7f", want: []KeyEvent{esc, altBackspace}},
		{name: "Esc three times", in: "\x1b\x1b\x1b", want: []KeyEvent{esc, esc, esc}},
		{name: "color of the terminal", in: "\x1b]11;rgb:1e/1e/1e\aa", want: []KeyEvent{char('a')}},
		{name: "color with another end", in: "\x1b]11;rgb:1e/1e/1e\x1b\\a", want: []KeyEvent{char('a')}},
		{name: "version of the terminal", in: "\x1bP>|term 1\x1b\\a", want: []KeyEvent{char('a')}},
		{name: "character after Alt+]", in: "\x1b]a", want: []KeyEvent{char('a')}},
		{name: "Ctrl+C after Alt+] and a character", in: "\x1b]a\x03", want: []KeyEvent{char('a'), press(KeyCtrlC)}},
		{name: "Up after Alt+Shift+P", in: "\x1bP\x1b[A", want: []KeyEvent{press(KeyArrowUp)}},
		{name: "mode of the terminal", in: "\x1b[?2026;2$ya", want: []KeyEvent{char('a')}},
		{name: "mouse click", in: "\x1b[M !\xffa", want: []KeyEvent{char('a')}},
		{name: "F1 in the Linux console", in: "\x1b[[Aa", want: []KeyEvent{char('a')}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseParts(xtermKeys, tt.in), "at once")
			assert.Equal(t, tt.want, parseParts(xtermKeys, strings.Split(tt.in, "")...), "by character")

			for i := range len(tt.in) + 1 {
				assert.Equal(t, tt.want, parseParts(xtermKeys, tt.in[:i], tt.in[i:]), "cut after byte %d", i)
			}
		})
	}
}

// TestParser_WordShortcuts checks every form of the shortcuts that edit by word, cut in two at every place and one
// byte after another, alone and between other keys.
func TestParser_WordShortcuts(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want KeyEvent
	}{
		{name: "Alt+Backspace as Ctrl+W", in: "\x17", want: altBackspace},
		{name: "Alt+Backspace with DEL", in: "\x1b\x7f", want: altBackspace},
		{name: "Alt+Backspace with BS", in: "\x1b\b", want: altBackspace},
		{name: "Alt+Left as Alt+B", in: "\x1bb", want: altLeft},
		{name: "Alt+Left", in: "\x1b[1;3D", want: altLeft},
		{name: "Alt+Left as Esc and Left", in: "\x1b\x1b[D", want: altLeft},
		{name: "Alt+Left in application mode", in: "\x1b\x1bOD", want: altLeft},
		{name: "Alt+Right as Alt+F", in: "\x1bf", want: altRight},
		{name: "Alt+Right", in: "\x1b[1;3C", want: altRight},
		{name: "Alt+Right as Esc and Right", in: "\x1b\x1b[C", want: altRight},
		{name: "Alt+Right in application mode", in: "\x1b\x1bOC", want: altRight},
		{name: "Alt+Delete as Alt+D", in: "\x1bd", want: altDelete},
		{name: "Alt+Delete", in: "\x1b[3;3~", want: altDelete},
		{name: "Alt+Delete as Esc and Delete", in: "\x1b\x1b[3~", want: altDelete},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			alone := []KeyEvent{tt.want}
			between := []KeyEvent{char('a'), tt.want, tt.want, char('A')}

			for i := range len(tt.in) + 1 {
				first, second := tt.in[:i], tt.in[i:]

				assert.Equal(t, alone, parseParts(xtermKeys, first, second), "cut after byte %d", i)
				assert.Equal(t, between, parseParts(xtermKeys, "a"+first, second+first, second+"A"), "cut after byte %d", i)
			}

			assert.Equal(t, alone, parseParts(xtermKeys, strings.Split(tt.in, "")...), "by byte")
		})
	}
}

// TestParser_KnownKeys checks every key of every terminal, cut after every byte, alone and between other keys.
func TestParser_KnownKeys(t *testing.T) {
	for _, term := range terms {
		t.Run(term.name, func(t *testing.T) {
			known := newParser(term.keys).keys

			for i, sequence := range term.keys {
				assert.Equal(t, press(KeyF1-Key(i)), known[sequence], "%q", sequence)
			}

			for sequence, event := range known {
				for i := range len(sequence) + 1 {
					got := parseParts(term.keys, sequence[:i], sequence[i:])
					assert.Equal(t, []KeyEvent{event}, got, "%q cut after byte %d", sequence, i)

					got = parseParts(term.keys, "\x1bb"+sequence[:i], sequence[i:]+"A")
					assert.Equal(t, []KeyEvent{alt('b'), event, char('A')}, got, "%q cut after byte %d", sequence, i)
				}
			}
		})
	}
}

func TestParser_CommonKeys(t *testing.T) {
	tests := []struct {
		in   string
		want Key
	}{
		{in: "\x1b[1~", want: KeyHome},
		{in: "\x1b[4~", want: KeyEnd},
		{in: "\x1bOA", want: KeyArrowUp},
		{in: "\x1b[11~", want: KeyF1},
	}

	for _, tt := range tests {
		assert.Equal(t, []KeyEvent{press(tt.want)}, parseParts(xtermKeys, tt.in), "%q", tt.in)
	}
}

// assertKeys checks the keys in what a terminal sends, cut in two at every place and one by one.
func assertKeys(t *testing.T, want []KeyEvent, in string) {
	t.Helper()

	assert.Equal(t, want, parseParts(xtermKeys, strings.Split(in, "")...), "%q by character", in)

	for i := range len(in) + 1 {
		assert.Equal(t, want, parseParts(xtermKeys, in[:i], in[i:]), "%q cut after byte %d", in, i)
	}
}

// TestParser_ExtendedForms checks what terminals add to the keys in the extended keyboard modes.
func TestParser_ExtendedForms(t *testing.T) {
	esc, ctrlC := press(KeyEsc), press(KeyCtrlC)

	tests := []struct {
		name string
		in   string
		want []KeyEvent
	}{
		{name: "Esc without modifiers", in: "\x1b[27u", want: []KeyEvent{esc}},
		{name: "Esc with empty modifiers", in: "\x1b[27;u", want: []KeyEvent{esc}},
		{name: "press", in: "\x1b[99;5:1u", want: []KeyEvent{ctrlC}},
		{name: "repeat", in: "\x1b[99;5:2u", want: []KeyEvent{ctrlC}},
		{name: "release", in: "\x1b[99;5:3u"},
		{name: "press and release", in: "\x1b[99;5:1u\x1b[99;5:3ua", want: []KeyEvent{ctrlC, char('a')}},
		{name: "release of Esc", in: "\x1b[27;1:3u"},
		{name: "text of the key", in: "\x1b[99;5;3u", want: []KeyEvent{ctrlC}},
		{name: "character with Shift", in: "\x1b[99:67;5u", want: []KeyEvent{ctrlC}},
		{name: "Russian layout", in: "\x1b[1089::99;5u", want: []KeyEvent{ctrlC}},
		{name: "Russian layout without the Latin key", in: "\x1b[1089;5u"},
		{name: "Latin layout with another place of C", in: "\x1b[99::105;5u", want: []KeyEvent{ctrlC}},
		{name: "capital letter of Caps Lock", in: "\x1b[27;5;67~", want: []KeyEvent{ctrlC}},
		{name: "Backspace that sends BS", in: "\x1b[27;3;8~", want: []KeyEvent{press(KeyCtrlW)}},

		{name: "Esc and Ctrl+C", in: "\x1b\x1b[27;5;99~", want: []KeyEvent{esc, ctrlC}},
		{name: "Esc and Ctrl+Y", in: "\x1b\x1b[27;5;121~a", want: []KeyEvent{char('a')}},

		{name: "Up with Num Lock", in: "\x1b[1;129A", want: []KeyEvent{press(KeyArrowUp)}},
		{name: "repeated Left", in: "\x1b[1;1:2D", want: []KeyEvent{press(KeyArrowLeft)}},
		{name: "released Left", in: "\x1b[1;1:3Da", want: []KeyEvent{char('a')}},
		{name: "Delete with Caps Lock", in: "\x1b[3;65~", want: []KeyEvent{press(KeyDelete)}},
		{name: "Alt+Left with Num Lock", in: "\x1b[1;131D", want: []KeyEvent{altLeft}},
		{name: "repeated Alt+Right", in: "\x1b[1;3:2C", want: []KeyEvent{altRight}},
		{name: "released Alt+Right", in: "\x1b[1;3:3Ca", want: []KeyEvent{char('a')}},
		{name: "Alt+Delete with Caps Lock", in: "\x1b[3;67~", want: []KeyEvent{altDelete}},
		{name: "Alt+Up with Num Lock", in: "\x1b[1;131Aa", want: []KeyEvent{char('a')}},
		{name: "Ctrl+Up with Num Lock", in: "\x1b[1;133Aa", want: []KeyEvent{char('a')}},
		{name: "not a number of an arrow", in: "\x1b[2;1Aa", want: []KeyEvent{char('a')}},
		{name: "F13 with Num Lock", in: "\x1b[25;129~a", want: []KeyEvent{char('a')}},

		{name: "no code", in: "\x1b[ua", want: []KeyEvent{char('a')}},
		{name: "no Latin key", in: "\x1b[1089::;5ua", want: []KeyEvent{char('a')}},
		{name: "code that is too big", in: "\x1b[99999999999;5ua", want: []KeyEvent{char('a')}},
		{name: "modifiers that are too small", in: "\x1b[27;0ua", want: []KeyEvent{char('a')}},
		{name: "modifiers that are not a number", in: "\x1b[99;<ua", want: []KeyEvent{char('a')}},
		{name: "reply with the mode of the keyboard", in: "\x1b[?1ua", want: []KeyEvent{char('a')}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertKeys(t, tt.want, tt.in)
		})
	}
}

// TestParser_ExtendedKeys checks every shortcut in both forms and with the locks, and keys that have no use.
func TestParser_ExtendedKeys(t *testing.T) {
	tests := []struct {
		name string
		want []KeyEvent
		code int
		mods int
	}{
		{name: "Esc", code: 27, mods: 1, want: []KeyEvent{press(KeyEsc)}},
		{name: "Ctrl+B", code: 'b', mods: 5, want: []KeyEvent{press(KeyCtrlB)}},
		{name: "Ctrl+C", code: 'c', mods: 5, want: []KeyEvent{press(KeyCtrlC)}},
		{name: "Ctrl+D", code: 'd', mods: 5, want: []KeyEvent{press(KeyCtrlD)}},
		{name: "Ctrl+L", code: 'l', mods: 5, want: []KeyEvent{press(KeyCtrlL)}},
		{name: "Ctrl+R", code: 'r', mods: 5, want: []KeyEvent{press(KeyCtrlR)}},
		{name: "Ctrl+S", code: 's', mods: 5, want: []KeyEvent{press(KeyCtrlS)}},
		{name: "Ctrl+U", code: 'u', mods: 5, want: []KeyEvent{press(KeyCtrlU)}},
		{name: "Ctrl+W", code: 'w', mods: 5, want: []KeyEvent{press(KeyCtrlW)}},
		{name: "Alt+B", code: 'b', mods: 3, want: []KeyEvent{alt('b')}},
		{name: "Alt+D", code: 'd', mods: 3, want: []KeyEvent{alt('d')}},
		{name: "Alt+F", code: 'f', mods: 3, want: []KeyEvent{alt('f')}},
		{name: "Alt+Backspace", code: 127, mods: 3, want: []KeyEvent{press(KeyCtrlW)}},

		{name: "Ctrl+Y", code: 'y', mods: 5},
		{name: "Ctrl+Shift+C", code: 'c', mods: 6},
		{name: "Ctrl+Alt+C", code: 'c', mods: 7},
		{name: "Super+C", code: 'c', mods: 9},
		{name: "Alt+X", code: 'x', mods: 3},
		{name: "Shift+Esc", code: 27, mods: 2},
		{name: "Shift+Enter", code: '\r', mods: 2},
	}

	const capsLock, numLock = 64, 128

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The character after the key must not be lost.
			want := append(slices.Clone(tt.want), char('A'))

			for _, locks := range []int{0, capsLock, numLock, capsLock + numLock} {
				assertKeys(t, want, fmt.Sprintf("\x1b[%d;%duA", tt.code, tt.mods+locks))
				assertKeys(t, want, fmt.Sprintf("\x1b[27;%d;%d~A", tt.mods+locks, tt.code))
			}
		})
	}
}

func TestParser_UnusualTerminalKeys(t *testing.T) {
	// The index of a sequence is its key: F1, F2 and so on.
	keys := []string{"", "\x1b", "\xffjunk", "\x1bA", "\x1bA\r", "\x1b[A", "\x1b[A"}

	tests := []struct {
		name string
		in   string
		want []KeyEvent
	}{
		{name: "Esc is not a sequence", in: "\x1b", want: []KeyEvent{press(KeyEsc)}},
		{name: "start of a longer key", in: "\x1bA", want: []KeyEvent{press(KeyF4)}},
		{name: "start of a longer key and a character", in: "\x1bAa", want: []KeyEvent{press(KeyF4), char('a')}},
		{name: "longer key", in: "\x1bA\r", want: []KeyEvent{press(KeyF5)}},
		{name: "first of two equal keys, not the common one", in: "\x1b[A", want: []KeyEvent{press(KeyF6)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i := range len(tt.in) + 1 {
				assert.Equal(t, tt.want, parseParts(keys, tt.in[:i], tt.in[i:]), "cut after byte %d", i)
			}
		})
	}
}

func TestParser_Pending(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{in: ""},
		{in: "a"},
		{in: "\x1bb"},
		{in: "\x1b[A"},
		{in: "\x1b", want: true},
		{in: "a\x1b", want: true},
		{in: "\x1b[", want: true},
		{in: "\x1bO", want: true},
		{in: "\x1b[2", want: true},
		{in: "\x1b\x1b", want: true},
		// The next byte tells whether a character is complete, so there is nothing to wait for.
		{in: "\xd1"},
	}

	for _, tt := range tests {
		p := newParser(xtermKeys)
		p.feed([]byte(tt.in))

		assert.Equal(t, tt.want, p.pending(), "%q", tt.in)
	}
}

func TestProduceEvents(t *testing.T) {
	const tick = time.Millisecond

	errRead := errors.New("read failed")

	type read struct {
		err error
		// data is what arrives at once, and after is the time since the read before.
		data  string
		after time.Duration
	}

	tests := []struct {
		name  string
		reads []read
		want  []KeyEvent
		// wait is the time after the last read. The keys that come later are not in want.
		wait time.Duration
	}{
		{name: "keys in one read", reads: []read{{data: "\x1bb\x1bbX"}}, want: []KeyEvent{alt('b'), alt('b'), char('X')}},
		{
			name:  "the rest arrives in time",
			reads: []read{{data: "\x1b[3"}, {data: "~", after: sequenceGap - tick}},
			want:  []KeyEvent{press(KeyDelete)},
		},
		{
			name:  "every part has its own time",
			reads: []read{{data: "\x1b"}, {data: "[", after: sequenceGap - tick}, {data: "A", after: sequenceGap - tick}},
			want:  []KeyEvent{press(KeyArrowUp)},
		},
		{
			name:  "the rest is late",
			reads: []read{{data: "\x1b"}, {data: "b", after: sequenceGap + tick}},
			want:  []KeyEvent{press(KeyEsc), char('b')},
		},
		{name: "Esc is not reported at once", reads: []read{{data: "\x1b"}}, wait: sequenceGap - tick},
		{name: "Esc is reported after the gap", reads: []read{{data: "\x1b"}}, wait: sequenceGap, want: []KeyEvent{press(KeyEsc)}},
		{name: "reading fails", reads: []read{{err: errRead}, {data: "a"}}, want: []KeyEvent{{Err: errRead}, char('a')}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				input, quit := make(chan inputEvent), make(chan bool)
				output := make(chan KeyEvent, 10)

				go produceEvents(newParser(xtermKeys), input, quit, output)

				for _, r := range tt.reads {
					time.Sleep(r.after)

					input <- inputEvent{data: []byte(r.data), err: r.err}
				}

				time.Sleep(tt.wait)
				synctest.Wait()

				quit <- true

				close(output)

				var got []KeyEvent
				for event := range output {
					got = append(got, event)
				}

				assert.Equal(t, tt.want, got)
			})
		})
	}
}

func TestLateEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		input := make(chan inputEvent)
		p := newParser(xtermKeys)

		p.feed([]byte("\x1b"))

		go func() { input <- inputEvent{data: []byte("[A")} }()

		synctest.Wait()
		assert.Equal(t, []KeyEvent{press(KeyArrowUp)}, lateEvents(p, input), "the rest has arrived")

		p.feed([]byte("\x1b"))
		assert.Equal(t, []KeyEvent{press(KeyEsc)}, lateEvents(p, input), "nothing has arrived")
	})
}

func TestProduceEvents_QuitsWhileNobodyTakesKeys(t *testing.T) {
	synctest.Test(t, func(_ *testing.T) {
		input, quit := make(chan inputEvent), make(chan bool)

		go produceEvents(newParser(xtermKeys), input, quit, make(chan KeyEvent))

		input <- inputEvent{data: []byte("abc")}

		synctest.Wait()

		quit <- true
	})
}
