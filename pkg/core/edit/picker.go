package edit

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/repo/history"
)

const (
	maxDisplayLines = 10
	pickerPrompt    = "fuzzy> "
)

// FuzzyPicker provides an interactive fuzzy search interface for history.
type FuzzyPicker struct {
	output  io.Writer
	input   <-chan core.KeyEvent
	history HistoryRepo
	// size returns the number of columns and rows of the terminal, or zeros if it is unknown.
	size func() (columns, rows int)
}

// NewFuzzyPicker creates a new FuzzyPicker instance.
func NewFuzzyPicker(output io.Writer, hist HistoryRepo) *FuzzyPicker {
	return &FuzzyPicker{
		output:  output,
		history: hist,
		size:    func() (columns, rows int) { return terminalSize(output) },
	}
}

// SetInput sets the input channel for the picker.
func (fp *FuzzyPicker) SetInput(input <-chan core.KeyEvent) {
	fp.input = input
}

// Pick displays an interactive fuzzy search interface and returns the selected request.
// Returns the selected request string or an error if interrupted or input unavailable.
// However the picking ends, the interface is cleared from the screen.
func (fp *FuzzyPicker) Pick(ctx context.Context) (string, error) {
	if fp.input == nil {
		return "", fmt.Errorf("input stream is not set")
	}

	defer func() { _ = fp.clearPicker() }()

	// Clear screen and show initial state
	if err := fp.render(""); err != nil {
		return "", err
	}

	state := &pickerState{
		query:       "",
		selectedIdx: 0,
	}

	for {
		select {
		case <-ctx.Done():
			return "", core.ErrInterrupted
		case e, ok := <-fp.input:
			if !ok {
				return "", fmt.Errorf("keyboard stream was unexpectedly closed")
			}

			result, done, err := fp.handlePickerKey(e, state)
			if err != nil {
				return "", err
			}

			if done {
				return result, nil
			}
		}
	}
}

// pickerState holds the current state of the picker.
type pickerState struct {
	query       string
	selectedIdx int
}

// handlePickerKey processes a single key event in the picker. Every key that does not end the picking draws the picker
// again, because the terminal may have another size since the last key.
// Returns the selected result, whether picking is done, and any error.
func (fp *FuzzyPicker) handlePickerKey(e core.KeyEvent, state *pickerState) (result string, done bool, err error) {
	switch e.Key {
	case core.KeyCtrlC, core.KeyCtrlD:
		return "", true, core.ErrInterrupted

	case core.KeyEsc:
		// The Alt shortcuts of the editors have no use here.
		if !e.IsAlt() {
			return "", true, core.ErrInterrupted
		}

	case core.KeyEnter:
		return fp.handleEnter(state)

	case core.KeyArrowUp:
		state.selectedIdx = max(state.selectedIdx-1, 0)

	case core.KeyArrowDown:
		// updateDisplay stops the selection at the last match that is shown.
		state.selectedIdx++

	case core.KeyBackspace, MacOSDeleteKey:
		if runes := []rune(state.query); len(runes) > 0 {
			state.setQuery(string(runes[:len(runes)-1]))
		}

	case core.KeyCtrlU:
		state.setQuery("")

	case core.KeySpace:
		// The keyboard sends a space as a key without a rune.
		state.setQuery(state.query + " ")

	default:
		if e.Key == 0 && e.Rune != 0 && e.Rune != '\n' {
			state.setQuery(state.query + string(e.Rune))
		}
	}

	if err := fp.updateDisplay(state); err != nil {
		return "", true, err
	}

	return "", false, nil
}

// setQuery changes the query and selects the best match of the new one.
func (s *pickerState) setQuery(query string) {
	s.query = query
	s.selectedIdx = 0
}

// handleEnter processes the Enter key to select the current item.
// It returns an empty string if no match is shown. If the selected match does not fit in the terminal anymore,
// it only draws the picker again, so that the user sees which match is selected instead.
func (fp *FuzzyPicker) handleEnter(state *pickerState) (result string, done bool, err error) {
	matches := fp.search(state.query)
	_, rows := fp.size()

	shown, _ := visibleMatches(len(matches), rows)

	switch {
	case state.selectedIdx < shown:
		return matches[state.selectedIdx].Request, true, nil
	case state.selectedIdx == 0:
		return "", true, nil
	}

	if err := fp.updateDisplay(state); err != nil {
		return "", true, err
	}

	return "", false, nil
}

// search returns the requests that match query. Spaces around the query are ignored,
// so a space typed after the last word of a request does not hide that request.
func (fp *FuzzyPicker) search(query string) []history.FuzzyMatch {
	return fp.history.FuzzySearch(strings.TrimSpace(query))
}

// updateDisplay performs a single fuzzy search and updates the display.
// If the selected match is not shown, the last one that is shown gets selected.
func (fp *FuzzyPicker) updateDisplay(state *pickerState) error {
	matches := fp.search(state.query)
	columns, rows := fp.size()
	columns = lineWidth(columns)

	shown, _ := visibleMatches(len(matches), rows)
	state.selectedIdx = max(min(state.selectedIdx, shown-1), 0)

	if err := fp.renderMatches(state.query, matches, columns, rows); err != nil {
		return err
	}

	return fp.highlightSelection(state.selectedIdx, matches[:shown], columns)
}

// render displays the fuzzy picker interface with current query and matches.
func (fp *FuzzyPicker) render(query string) error {
	columns, rows := fp.size()

	return fp.renderMatches(query, fp.search(query), lineWidth(columns), rows)
}

// lineWidth returns the number of columns a line of the picker may take in a terminal with the given columns.
// Every line must stay in one terminal row, because the picker counts lines to find its way back to the query.
func lineWidth(columns int) int {
	if columns <= 0 {
		return math.MaxInt
	}

	// The last column is left for the cursor. A terminal has no room for it after a full row.
	return max(columns-1, 1)
}

// listRows returns the number of rows for the list under the query in a terminal with the given rows.
// If those are unknown, there is room for the longest list.
func listRows(rows int) int {
	if rows <= 0 {
		return maxDisplayLines + 1
	}

	// One row is left for the prompt of the editor above the picker, and one is for the query.
	return max(rows-2, 0) //nolint:mnd // two rows
}

// visibleMatches returns how many of the matches are shown in a terminal with the given rows, or 0 rows if they are
// unknown. It also reports whether a line with the number of the other matches follows them.
func visibleMatches(total, rows int) (shown int, isCounted bool) {
	room := listRows(rows)

	shown = min(total, maxDisplayLines, room)
	if shown == total || room <= 1 {
		return shown, false
	}

	return min(shown, room-1), true
}

// formatQueryLine returns the prompt and the query. If they take more than columns, only the end of the query is shown,
// where the cursor is. The prompt is left out if there is no room for the query after it.
// Control characters in the query are shown as escapes.
func formatQueryLine(query string, columns int) string {
	runes := []rune(query)
	query = string(shown(runes, 0, len(runes)))

	if columns <= len(pickerPrompt) {
		return cutStart(query, columns)
	}

	return pickerPrompt + cutStart(query, columns-len(pickerPrompt))
}

// renderMatches displays the fuzzy picker interface with provided matches: as many as fit in the given terminal rows.
// It takes at most columns in every row.
func (fp *FuzzyPicker) renderMatches(query string, matches []history.FuzzyMatch, columns, rows int) error {
	queryLine := formatQueryLine(query, columns)
	lines := []string{queryLine}

	shown, isCounted := visibleMatches(len(matches), rows)
	for i, match := range matches[:shown] {
		lines = append(lines, formatMatchLine(match, i == 0, columns))
	}

	// Show count if there are more matches
	switch {
	case isCounted:
		lines = append(lines, formatNote(fmt.Sprintf("... and %d more", len(matches)-shown), columns))
	case len(matches) == 0 && listRows(rows) > 0:
		lines = append(lines, formatNote("No matches", columns))
	}

	// Move cursor to beginning and clear from cursor to end of screen.
	// A line break after the last line could scroll the screen, so there is none.
	output := "\r\033[K\033[J" + strings.Join(lines, "\n")

	// Move cursor back to query line
	if below := len(lines) - 1; below > 0 {
		output += fmt.Sprintf("\033[%dA", below)
	}

	output += "\r" + queryLine

	_, err := fmt.Fprint(fp.output, output)

	return err
}

// formatNote formats a gray line that is not a match, in at most columns.
func formatNote(note string, columns int) string {
	return fmt.Sprintf("\033[90m%s\033[0m", cutEnd(note, columns))
}

// highlightSelection updates the display to show the selected item. It takes the matches that are on the screen.
// The cursor must be at the end of the query, and it is there again afterwards.
func (fp *FuzzyPicker) highlightSelection(selectedIdx int, shown []history.FuzzyMatch, columns int) error {
	// The first line under the query, if there is one, is not a match and must stay.
	if len(shown) == 0 {
		return nil
	}

	// Save the cursor position and move to first match line
	output := "\0337\r\033[1B\033[K"

	for i, match := range shown {
		if i > 0 {
			output += "\n\r\033[K"
		}

		output += formatMatchLine(match, i == selectedIdx, columns)
	}

	// Move cursor back to the end of the query
	output += "\0338"

	_, err := fmt.Fprint(fp.output, output)

	return err
}

// formatMatchLine formats a match for display with highlighting, in one line that takes at most columns.
func formatMatchLine(match history.FuzzyMatch, isSelected bool, columns int) string {
	const (
		maxLineLength  = 100
		marker         = "> "
		selectedFormat = "\033[7m%s\033[0m" // Reverse video for selection
	)

	display := match.Request
	// Truncate long lines (UTF-8 safe)
	runes := []rune(display)
	if len(runes) > maxLineLength {
		display = string(runes[:maxLineLength-len(ellipsis)]) + ellipsis
	}

	// Replace newlines, tabs and other control characters with spaces for display: they would move the cursor
	display = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}

		return r
	}, display)

	if isSelected {
		return fmt.Sprintf(selectedFormat, cutEnd(marker+display, columns))
	}

	return cutEnd("  "+display, columns)
}

// clearPicker clears the picker interface from the screen.
func (fp *FuzzyPicker) clearPicker() error {
	// Clear current line and all lines below
	output := "\r\033[K\033[J"
	_, err := fmt.Fprint(fp.output, output)

	return err
}
