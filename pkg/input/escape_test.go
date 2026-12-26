package input

import (
	"testing"

	"github.com/eiannone/keyboard"
	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
)

func TestSequenceJoiner(t *testing.T) {
	esc := core.KeyEvent{Key: core.KeyEsc}
	alt := func(r rune) core.KeyEvent { return core.KeyEvent{Key: core.KeyEsc, Rune: r} }
	char := func(r rune) core.KeyEvent { return core.KeyEvent{Rune: r} }
	key := func(k core.Key) core.KeyEvent { return core.KeyEvent{Key: k} }

	tests := []struct {
		name string
		in   []core.KeyEvent
		want []core.KeyEvent
		// wantHeld are the events that are still kept after the last one of in.
		wantHeld []core.KeyEvent
	}{
		{name: "character", in: []core.KeyEvent{char('a')}, want: []core.KeyEvent{char('a')}},
		{name: "whole key", in: []core.KeyEvent{key(core.KeyArrowUp)}, want: []core.KeyEvent{key(core.KeyArrowUp)}},
		{name: "whole Alt+letter", in: []core.KeyEvent{alt('b')}, want: []core.KeyEvent{alt('b')}},
		{name: "lone Esc", in: []core.KeyEvent{esc}, wantHeld: []core.KeyEvent{esc}},
		{name: "Alt+O", in: []core.KeyEvent{alt('O')}, wantHeld: []core.KeyEvent{alt('O')}},
		{name: "Alt+letter in parts", in: []core.KeyEvent{esc, char('b')}, want: []core.KeyEvent{alt('b')}},
		{name: "Up in application mode", in: []core.KeyEvent{alt('O'), char('A')}, want: []core.KeyEvent{key(core.KeyArrowUp)}},
		{name: "Down in three parts", in: []core.KeyEvent{esc, char('O'), char('B')}, want: []core.KeyEvent{key(core.KeyArrowDown)}},
		{name: "Right in normal mode", in: []core.KeyEvent{alt('['), char('C')}, want: []core.KeyEvent{key(core.KeyArrowRight)}},
		{name: "Left after Esc", in: []core.KeyEvent{esc, char('['), char('D')}, want: []core.KeyEvent{key(core.KeyArrowLeft)}},
		{name: "Home", in: []core.KeyEvent{alt('['), char('H')}, want: []core.KeyEvent{key(core.KeyHome)}},
		{name: "End with a digit", in: []core.KeyEvent{alt('['), char('4'), char('~')}, want: []core.KeyEvent{key(core.KeyEnd)}},
		{name: "Delete", in: []core.KeyEvent{esc, char('['), char('3'), char('~')}, want: []core.KeyEvent{key(core.KeyDelete)}},
		{
			name: "unknown sequence",
			in:   []core.KeyEvent{alt('['), char('1'), char(';'), char('5'), char('D'), char('x')},
			want: []core.KeyEvent{alt('['), char('x')},
		},
		{name: "character after Esc", in: []core.KeyEvent{esc, char(':')}, want: []core.KeyEvent{esc, char(':')}},
		{
			name: "character after an unknown key",
			in:   []core.KeyEvent{alt('['), char('a')},
			want: []core.KeyEvent{alt('['), char('a')},
		},
		{
			name: "digit after an unknown key",
			in:   []core.KeyEvent{alt('['), char('5'), char('a')},
			want: []core.KeyEvent{alt('['), char('5'), char('a')},
		},
		{
			name: "capital letter after an unknown key",
			in:   []core.KeyEvent{alt('['), char('X')},
			want: []core.KeyEvent{alt('['), char('X')},
		},
		{name: "F1", in: []core.KeyEvent{alt('O'), char('P')}, want: []core.KeyEvent{key(core.Key(keyboard.KeyF1))}},
		{
			name: "Page Up",
			in:   []core.KeyEvent{alt('['), char('5'), char('~')},
			want: []core.KeyEvent{key(core.Key(keyboard.KeyPgup))},
		},
		{name: "digit that the library dropped", in: []core.KeyEvent{alt('['), char('~')}, want: []core.KeyEvent{alt('[')}},
		{name: "key after Esc", in: []core.KeyEvent{esc, key(core.KeyCtrlC)}, want: []core.KeyEvent{esc, key(core.KeyCtrlC)}},
		{name: "Esc twice", in: []core.KeyEvent{esc, esc}, want: []core.KeyEvent{esc}, wantHeld: []core.KeyEvent{esc}},
		{
			name: "key after the start of a sequence",
			in:   []core.KeyEvent{alt('['), char('1'), key(core.KeyEnter), char('a')},
			want: []core.KeyEvent{alt('['), char('1'), key(core.KeyEnter), char('a')},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				joiner sequenceJoiner
				got    []core.KeyEvent
			)

			for _, event := range tt.in {
				got = append(got, joiner.next(event)...)
			}

			assert.Equal(t, tt.want, got)
			assert.Equal(t, len(tt.wantHeld) > 0, joiner.pending())
			assert.Equal(t, tt.wantHeld, joiner.flush())
			assert.False(t, joiner.pending())
		})
	}
}
