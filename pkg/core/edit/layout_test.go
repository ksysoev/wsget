package edit

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// above is a row that is on the screen before the editor starts. The editor must not change it.
const above = "top"

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// screen is a terminal. Like a real one, it keeps the cursor in a row that has just become full until the next
// character comes. Unlike a real one, it fails if the cursor is moved out of the screen.
type screen struct {
	t       *testing.T
	rows    [][]string
	columns int
	// height is the number of rows, or 0 if the screen never scrolls.
	height int
	// top is the first row on the screen. The ones before it were scrolled off.
	top    int
	row    int
	column int
	// savedRow and savedColumn are the position of the cursor that the program saved.
	savedRow    int
	savedColumn int
	isRowFull   bool
	isJoined    bool
}

func newScreen(t *testing.T, columns int) *screen {
	t.Helper()

	return &screen{t: t, columns: columns}
}

func (s *screen) line() []string {
	for len(s.rows) <= s.row {
		s.rows = append(s.rows, make([]string, s.columns))
	}

	if s.height > 0 {
		s.top = max(s.top, s.row-s.height+1)
	}

	return s.rows[s.row]
}

func (s *screen) write(output string) {
	s.t.Helper()

	runes := []rune(output)
	for i := 0; i < len(runes); i++ {
		// Only the emoji that are written together are joined.
		if runes[i] < ' ' {
			s.isJoined = false
		}

		switch r := runes[i]; r {
		case '\x1b':
			i += s.escape(string(runes[i:])) - 1
		case '\r':
			s.column, s.isRowFull = 0, false
		case '\n':
			// The terminal driver adds the carriage return.
			s.row++
			s.column, s.isRowFull = 0, false
			s.line()
		case '\b':
			s.column, s.isRowFull = max(s.column-1, 0), false
		case '\t':
			s.column = min((s.column/8+1)*8, s.columns-1)
		default:
			s.put(r)
		}
	}
}

func (s *screen) put(r rune) {
	taken := cellWidth(r)
	if taken == 0 || (taken == 2 && s.isJoined) {
		s.isJoined = r == joiner

		if r >= ' ' {
			s.combine(r)
		}

		return
	}

	s.isJoined = false

	if s.isRowFull || s.column+taken > s.columns {
		s.row++
		s.column, s.isRowFull = 0, false
	}

	line := s.line()
	line[s.column] = string(r)

	if taken == 2 {
		line[s.column+1] = ""
	}

	s.column += taken
	if s.column == s.columns {
		s.column, s.isRowFull = s.columns-1, true
	}
}

// combine adds r to the character before the cursor.
func (s *screen) combine(r rune) {
	line := s.line()

	column := s.column
	if !s.isRowFull {
		column--
	}

	// The second cell of a wide character is empty.
	if column > 0 && line[column] == "" {
		if before, _ := utf8.DecodeRuneInString(line[column-1]); cellWidth(before) > 1 {
			column--
		}
	}

	if column >= 0 {
		line[column] += string(r)
	}
}

// escape runs the escape code at the beginning of output and returns its length.
func (s *screen) escape(output string) int {
	s.t.Helper()

	var (
		count int
		code  rune
	)

	switch {
	case strings.HasPrefix(output, "\x1b[J"):
		clear(s.line()[s.column:])

		s.rows = s.rows[:s.row+1]

		return len("\x1b[J")
	case strings.HasPrefix(output, LineClear):
		clear(s.line())
		return len(LineClear)
	case strings.HasPrefix(output, "\x1b[K"):
		clear(s.line()[s.column:])
		return len("\x1b[K")
	case strings.HasPrefix(output, "\x1b7"):
		s.savedRow, s.savedColumn = s.row, s.column
		return len("\x1b7")
	case strings.HasPrefix(output, "\x1b8"):
		s.row, s.column, s.isRowFull = s.savedRow, s.savedColumn, false
		return len("\x1b8")
	}

	_, err := fmt.Sscanf(output, "\x1b[%d%c", &count, &code)
	require.NoError(s.t, err, "output: %q", output)

	switch code {
	case 'A':
		s.row -= count
		require.GreaterOrEqual(s.t, s.row, s.top, "the cursor left the screen")
	case 'B':
		s.row += count
		require.Less(s.t, s.row, len(s.rows), "the cursor moved to a row that may not be on the screen")
	case 'M':
		require.LessOrEqual(s.t, s.row+count, len(s.rows))

		s.rows = append(s.rows[:s.row], s.rows[s.row+count:]...)
		s.column = 0
	case 'm':
		// Colors are not kept.
	case 'C':
		s.column = min(s.column+count, s.columns-1)
	default:
		require.Fail(s.t, "unknown escape code", "output: %q", output)
	}

	s.isRowFull = false

	return len(fmt.Sprintf("\x1b[%d%c", count, code))
}

// String returns the rows of the screen, without blanks at their ends and without blank rows at the end.
func (s *screen) String() string {
	var output strings.Builder

	for _, line := range s.rows {
		row := ""

		for _, char := range line {
			if char == "" {
				char = " "
			}

			row += char
		}

		output.WriteString(strings.TrimRight(row, " ") + "\n")
	}

	return strings.TrimRight(output.String(), "\n")
}

func newWrappedContent(columns int, prompt string) *Content {
	return newTallContent(columns, 0, prompt)
}

// newTallContent returns a Content for a terminal with the given number of columns and rows.
func newTallContent(columns, height int, prompt string) *Content {
	return &Content{size: func() (int, int) { return columns, height }, prompt: prompt}
}

// showContent returns a screen that shows an editor with the text and the cursor at pos, every character in its cell.
func showContent(t *testing.T, columns int, prompt string, text []rune, pos int) *screen {
	t.Helper()

	want := newScreen(t, columns)
	want.write(above + "\n" + prompt)

	l := layout{columns: columns, start: len(prompt)}
	pos = len(shown(text, 0, pos))
	text = shown(text, 0, len(text))

	moveTo := func(pos int) {
		at := l.end(text[:pos])
		want.row, want.column, want.isRowFull, want.isJoined = at.row+1, at.column, false, false
	}

	for i, r := range text {
		// A combining character is written right after the one it modifies. A line break or a tab moves the cursor.
		if !isCombining(text, i) || (i > 0 && text[i-1] < ' ') {
			moveTo(i)
		}

		want.put(r)
	}

	moveTo(pos)

	return want
}

func TestShown(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "empty"},
		{name: "no control characters", text: "a é 你\t\nb", want: "a é 你\t\nb"},
		{name: "ESC sequence", text: "a\x1b[2Jb", want: `a\u001b[2Jb`},
		{name: "ends of the ranges", text: "\x00\x1f\x7f\u0080\u009f\u00a0", want: `\u0000\u001f\u007f\u0080\u009f` + "\u00a0"},
		{name: "carriage return before a newline", text: "a\r\nb", want: "a\nb"},
		{name: "carriage return on its own", text: "a\rb\r", want: `a\u000db\u000d`},
		{name: "two carriage returns", text: "\r\r\n", want: `\u000d` + "\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := []rune(tt.text)
			assert.Equal(t, tt.want, string(shown(text, 0, len(text))))
			assert.Equal(t, tt.text, string(text), "the text must not change")
		})
	}
}

func TestShown_CarriageReturnAtEndOfPart(t *testing.T) {
	text := []rune("a\r\nb\rc")

	assert.Equal(t, "a", string(shown(text, 0, 2)))
	assert.Equal(t, `b\u000d`, string(shown(text, 3, 5)))
}

func TestContent_ControlCharacterIsOneSymbol(t *testing.T) {
	for _, columns := range []int{0, 5, 40} {
		t.Run(fmt.Sprintf("%d columns", columns), func(t *testing.T) {
			c := newWrappedContent(columns, "")
			s := newScreen(t, max(columns, 5))

			if columns == 0 {
				s = newScreen(t, 100)
			}

			l := layout{columns: columns}
			check := func(text, wantShown string, before string) {
				t.Helper()
				assert.Equal(t, text, c.String())
				assert.Equal(t, wantShown, strings.ReplaceAll(strings.TrimPrefix(s.String(), above+"\n"), "\n", ""))

				at := l.end([]rune(before))
				assert.Equal(t, []int{at.row + 1, at.column}, []int{s.row, s.column})
			}

			s.write(above + "\n")
			s.write(c.ReplaceText("a\x1b\u009bb"))
			check("a\x1b\u009bb", `a\u001b\u009bb`, `a\u001b\u009bb`)

			s.write(c.MovePositionLeft())
			s.write(c.MovePositionLeft())
			check("a\x1b\u009bb", `a\u001b\u009bb`, `a\u001b`)

			s.write(c.RemovePrevSymbol())
			check("a\u009bb", `a\u009bb`, `a`)

			s.write(c.MovePositionRight())
			check("a\u009bb", `a\u009bb`, `a\u009b`)

			s.write(c.MovePositionLeft())
			s.write(c.RemoveNextSymbol())
			check("ab", `ab`, `a`)

			s.write(c.InsertSymbol('\x00'))
			check("a\x00b", `a\u0000b`, `a\u0000`)

			s.write(c.Clear())
			assert.Equal(t, above, s.String())
			assert.Equal(t, []int{1, 0}, []int{s.row, s.column})
		})
	}
}

func TestLayout_End(t *testing.T) {
	tests := []struct {
		name string
		text string
		l    layout
		want cell
	}{
		{name: "empty", l: layout{columns: 5}, want: cell{}},
		{name: "after a prompt", l: layout{columns: 5, start: 1}, want: cell{column: 1}},
		{name: "one row", text: "abcd", l: layout{columns: 5}, want: cell{column: 4}},
		{name: "full row", text: "abcde", l: layout{columns: 5}, want: cell{row: 1}},
		{name: "full row with a prompt", text: "abcd", l: layout{columns: 5, start: 1}, want: cell{row: 1}},
		{name: "two rows", text: "abcdef", l: layout{columns: 5}, want: cell{row: 1, column: 1}},
		{name: "full row and a line break", text: "abcde\nf", l: layout{columns: 5}, want: cell{row: 2, column: 1}},
		{name: "unknown width", text: "abcdef\ngh", want: cell{row: 1, column: 2}},
		{name: "wide characters", text: "你好", l: layout{columns: 5}, want: cell{column: 4}},
		{name: "wide character in the last column", text: "你好世", l: layout{columns: 5}, want: cell{row: 1, column: 2}},
		{name: "combining character", text: "abcde\u0301", l: layout{columns: 6}, want: cell{column: 5}},
		{name: "Korean letters", text: "\u1112\u1161\u11ab", l: layout{columns: 5}, want: cell{column: 2}},
		{name: "skin tone", text: "👍🏽", l: layout{columns: 5}, want: cell{column: 2}},
		{name: "joined emoji", text: "👨\u200d👩\u200d👧a", l: layout{columns: 5}, want: cell{column: 3}},
		{name: "carriage return", text: "abc\r\nd", l: layout{columns: 5}, want: cell{row: 1, column: 1}},
		{name: "full row, a carriage return and a newline", text: "abcde\r\n", l: layout{columns: 5}, want: cell{row: 2}},
		{name: "escape", text: "a\x1b", l: layout{columns: 10}, want: cell{column: 7}},
		{name: "escape fills the row", text: "a\x1b", l: layout{columns: 7}, want: cell{row: 1}},
		{name: "escape wraps", text: "abc\x1b", l: layout{columns: 5}, want: cell{row: 1, column: 4}},
		{name: "escape in several rows", text: "\x1b", l: layout{columns: 2}, want: cell{row: 3}},
		{name: "carriage return on its own", text: "abc\rd", l: layout{columns: 20}, want: cell{column: 10}},
		{name: "tab", text: "a\tb", l: layout{columns: 20}, want: cell{column: 9}},
		{name: "tab stops in the last column", text: "a\t", l: layout{columns: 5}, want: cell{column: 4}},
		{name: "wide character in one column", text: "你", l: layout{columns: 1}, want: cell{row: 1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.l.cellOf([]rune(tt.text), utf8.RuneCountInString(tt.text)))
		})
	}
}

func TestContent_ClearsWrappedText(t *testing.T) {
	tests := []struct {
		name   string
		prompt string
		text   string
		pos    int
	}{
		{name: "one row", text: strings.Repeat("a", 39), pos: 39},
		{name: "full row", text: strings.Repeat("a", 40), pos: 40},
		{name: "two rows", text: strings.Repeat("a", 50), pos: 50},
		{name: "two rows with the cursor in the first", text: strings.Repeat("a", 50), pos: 3},
		{name: "two full rows", text: strings.Repeat("a", 80), pos: 80},
		{name: "wrapped lines", text: strings.Repeat("a", 50) + "\n" + strings.Repeat("b", 90) + "\nc", pos: 60},
		{name: "full row and a line break", text: strings.Repeat("a", 40) + "\nb", pos: 42},
		{name: "wide characters", text: "a" + strings.Repeat("你", 45), pos: 46},
		{name: "combining characters", text: strings.Repeat("e\u0301", 35), pos: 70},
		{name: "joined emoji", text: strings.Repeat("👨\u200d👩\u200d👧", 7), pos: 35},
		{name: "full row and CRLF", text: strings.Repeat("a", 40) + "\r\nb", pos: 43},
		{name: "one row with a prompt", prompt: ":", text: strings.Repeat("a", 38), pos: 38},
		{name: "full row with a prompt", prompt: ":", text: strings.Repeat("a", 39), pos: 39},
		{name: "two rows with a prompt", prompt: ":", text: strings.Repeat("a", 50), pos: 50},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newWrappedContent(40, tt.prompt)
			s := newScreen(t, 40)

			s.write(above + "\n" + tt.prompt)
			s.write(c.ReplaceText(tt.text))
			s.write(c.MoveToPosition(tt.pos))
			s.write(c.ReplaceText("new"))
			assert.Equal(t, above+"\n"+tt.prompt+"new", s.String())

			s.write(c.ReplaceText(tt.text))
			s.write(c.Clear())
			assert.Equal(t, strings.TrimSpace(above+"\n"+tt.prompt), s.String())
			assert.Equal(t, 1, s.row)
			assert.Equal(t, len(tt.prompt), s.column)
		})
	}
}

func TestContent_WritesPromptErasedByFuzzySearch(t *testing.T) {
	const text = "a text that takes more than one row with the prompt"

	for _, before := range []string{"", text} {
		c := newWrappedContent(40, ":")
		s := newScreen(t, 40)

		s.write(above + "\n:")
		s.write(c.ReplaceText(before))
		s.write(ReturnCarriage + LineClear)
		s.write(c.ReplaceText("found"))
		assert.Equal(t, above+"\n:found", s.String(), "text before the search: %q", before)
	}
}

func TestContent_DeletesCombiningCharacter(t *testing.T) {
	c := newWrappedContent(40, "")
	s := newScreen(t, 40)

	s.write(c.ReplaceText("cafe\u0301 x"))
	s.write(c.MoveToPosition(5))
	s.write(c.RemovePrevSymbol())
	assert.Equal(t, "cafe x", s.String())
	assert.Equal(t, 4, s.column)
}

func TestEditor_SlowKeyIsNotAPause(t *testing.T) {
	output := writerFunc(func(p []byte) (int, error) {
		time.Sleep(2 * PastingTimingThresholdInMicrosec * time.Microsecond)
		return len(p), nil
	})
	editor := NewEditor(output, NewMockHistoryRepo(t), false)

	_, _, err := editor.handleKey(core.KeyEvent{Rune: 'a'})
	require.NoError(t, err)
	assert.True(t, editor.isPasting())
}

// showOnly removes the rows of the text that an editor in a terminal with the given height hides, if top is the first
// row it shows and total the number of rows the text takes. It fails if the cursor is hidden, or if there is room
// for more rows.
func (s *screen) showOnly(top, total, height int) {
	s.t.Helper()

	if height == 0 {
		require.Zero(s.t, top)
		return
	}

	// The cursor may be in a row without characters after the last one.
	s.line()

	shown := height - 1

	require.LessOrEqual(s.t, top, max(total-shown, 0), "there is room for the rows above")

	s.rows = append(s.rows[:1], s.rows[1+top:min(1+top+shown, len(s.rows))]...)
	s.row -= top

	require.Positive(s.t, s.row, "the cursor is above the visible rows")
	require.Less(s.t, s.row, 1+shown, "the cursor is below the visible rows")
}

func TestContent_EditsBeginningOfTallText(t *testing.T) {
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}

	tests := []struct {
		name string
		text string
		want []string
	}{
		{
			name: "one long line",
			text: strings.Repeat("a", 3000),
			want: append([]string{"aXa" + strings.Repeat("a", 77)}, slices.Repeat([]string{strings.Repeat("a", 80)}, 22)...),
		},
		{
			name: "many lines",
			text: strings.Join(lines, "\n"),
			want: append([]string{"lXine 0"}, lines[1:23]...),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTallContent(80, 24, "")
			s := newScreen(t, 80)
			s.height = 24
			s.write(above + "\n")

			for _, r := range tt.text {
				s.write(c.InsertSymbol(r))
			}

			assert.Zero(t, s.top, "the text must not scroll the screen")

			s.write(c.MoveToPosition(1))
			s.write(c.InsertSymbol('X'))
			assert.Equal(t, above+"\n"+strings.Join(tt.want, "\n"), s.String())
			assert.Equal(t, []int{1, 2}, []int{s.row, s.column})

			s.write(c.Clear())
			assert.Equal(t, above, s.String())
			assert.Equal(t, []int{1, 0}, []int{s.row, s.column})
		})
	}
}

func TestContent_PastesTallTextWithoutRepainting(t *testing.T) {
	c := newTallContent(80, 24, "")
	written := 0

	for range 1000 {
		for _, r := range "a line\n" {
			written += len(c.InsertSymbol(r))
		}
	}

	assert.Less(t, written, 7000+1000*len("\x1b[22A\r\x1b[1M\x1b[21B\r\x1b[6C"))
}

func TestContent_ResizedTerminal(t *testing.T) {
	text := "0\n1\n2\n3\n4\n5\n6\n7\n8\n9"

	tests := []struct {
		name          string
		run           func(c *Content) string
		want          string
		before, after int
	}{
		{name: "higher", before: 5, after: 20, run: (*Content).MovePositionLeft, want: text},
		{name: "a bit higher", before: 5, after: 7, run: (*Content).MovePositionLeft, want: "4\n5\n6\n7\n8\n9"},
		{name: "lower", before: 20, after: 4, run: (*Content).MovePositionLeft, want: "7\n8\n9"},
		{name: "typing in a higher one", before: 5, after: 20, run: func(c *Content) string { return c.InsertSymbol('x') }, want: text + "x"},
		{name: "clear", before: 5, after: 20, run: (*Content).Clear, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			height := tt.before
			c := &Content{size: func() (int, int) { return 10, height }}
			s := newScreen(t, 10)
			s.write(above + "\n")
			s.write(c.ReplaceText(text))

			height = tt.after
			s.write(tt.run(c))
			assert.Equal(t, strings.TrimSpace(above+"\n"+tt.want), s.String())
		})
	}
}

func TestContent_ResizedTerminalKeepsTextThatFits(t *testing.T) {
	columns, rows := 120, 24
	c := &Content{size: func() (int, int) { return columns, rows }}
	c.ReplaceText(strings.Repeat("a", 100))

	// A terminal may not wrap the text again, so going up to its first row could erase what is above it.
	columns, rows = 40, 20

	assert.Equal(t, "x", c.InsertSymbol('x'))
	assert.Equal(t, "\r\x1b[20C", c.MovePositionLeft())
}

// TestContent_ScreenShowsText does random changes and checks after each that the screen shows the text and the cursor.
func TestContent_ScreenShowsText(t *testing.T) {
	const changes = 400

	symbols := map[string][]rune{
		"latin":             []rune("ab c."),
		"lines":             []rune("abcdefg \n"),
		"emoji":             []rune("a👨\u200d\u200d👧\n"),
		"mixed":             []rune("ab你好 é\u0301\t\n"),
		"controls":          []rune("ab \x1b\u009b\r\r\n\n\t"),
		"controls and wide": []rune("a你\u0301\u200d👧\x00\r\n"),
	}

	for name, alphabet := range symbols {
		for _, prompt := range []string{"", ":"} {
			for _, size := range [][2]int{
				{4, 0}, {7, 0}, {20, 0}, {1000, 0},
				{3, 4}, {4, 2}, {4, 3}, {7, 5}, {20, 3}, {20, 6}, {1000, 3}, {1000, 6},
			} {
				columns, height := size[0], size[1]

				t.Run(fmt.Sprintf("%s/prompt %q/%d columns/%d rows", name, prompt, columns, height), func(t *testing.T) {
					rnd := rand.New(rand.NewPCG(1, uint64(columns))) //nolint:gosec // repeatable test data
					c := newTallContent(columns, height, prompt)
					s := newScreen(t, columns)
					s.height = height
					s.write(above + "\n" + prompt)

					randomText := func() string {
						text := make([]rune, rnd.IntN(30))
						for i := range text {
							text[i] = alphabet[rnd.IntN(len(alphabet))]
						}

						return string(text)
					}

					insert := func() string { return c.InsertSymbol(alphabet[rnd.IntN(len(alphabet))]) }

					operations := []struct {
						run  func() string
						name string
					}{
						{name: "insert", run: insert},
						{name: "insert", run: insert},
						{name: "insert", run: insert},
						{name: "replace", run: func() string { return c.ReplaceText(randomText()) }},
						{name: "clear", run: c.Clear},
						{name: "left", run: c.MovePositionLeft},
						{name: "right", run: c.MovePositionRight},
						{name: "next word", run: c.MoveToNextWord},
						{name: "previous word", run: c.MoveToPrevWord},
						{name: "row start", run: c.MoveToRowStart},
						{name: "row end", run: c.MoveToRowEnd},
						{name: "end", run: c.MoveToEnd},
						{name: "position", run: func() string { return c.MoveToPosition(rnd.IntN(len(c.text) + 1)) }},
						{name: "backspace", run: c.RemovePrevSymbol},
						{name: "delete", run: c.RemoveNextSymbol},
						{name: "delete previous word", run: c.DeleteToPrevWord},
						{name: "delete next word", run: c.DeleteToNextWord},
					}

					for range changes {
						op := operations[rnd.IntN(len(operations))]
						before, pos := c.String(), c.pos
						output := op.run()
						s.write(output)

						want := showContent(t, columns, prompt, c.text, c.pos)
						want.showOnly(c.view.top, c.layout().cellOf(c.text, len(c.text)).row+1, height)

						context := fmt.Sprintf("%s of %q at %d wrote %q", op.name, before, pos, output)

						require.Equal(t, want.String(), s.String(), context)
						require.Equal(t, []int{want.row, want.column}, []int{s.row, s.column}, context)
					}
				})
			}
		}
	}
}
