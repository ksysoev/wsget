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
	// width returns the number of columns of the terminal, or 0 if it is unknown.
	width func() int
}

// NewFuzzyPicker creates a new FuzzyPicker instance.
func NewFuzzyPicker(output io.Writer, hist HistoryRepo) *FuzzyPicker {
	return &FuzzyPicker{
		output:  output,
		history: hist,
		width:   func() int { return terminalWidth(output) },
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

// handlePickerKey processes a single key event in the picker.
// Returns the selected result, whether picking is done, and any error.
func (fp *FuzzyPicker) handlePickerKey(e core.KeyEvent, state *pickerState) (result string, done bool, err error) {
	switch e.Key {
	case core.KeyCtrlC, core.KeyCtrlD, core.KeyEsc:
		return "", true, core.ErrInterrupted

	case core.KeyEnter:
		return fp.handleEnter(state)

	case core.KeyArrowUp:
		return fp.handleArrowUp(state)

	case core.KeyArrowDown:
		return fp.handleArrowDown(state)

	case core.KeyBackspace, MacOSDeleteKey:
		return fp.handleBackspace(state)

	case core.KeyCtrlU:
		return fp.handleClearQuery(state)

	case core.KeySpace:
		// The keyboard sends a space as a key without a rune.
		return fp.handleCharInput(core.KeyEvent{Rune: ' '}, state)

	default:
		return fp.handleCharInput(e, state)
	}
}

// handleEnter processes the Enter key to select the current item.
func (fp *FuzzyPicker) handleEnter(state *pickerState) (result string, done bool, err error) {
	matches := fp.search(state.query)

	if len(matches) > 0 && state.selectedIdx < len(matches) {
		return matches[state.selectedIdx].Request, true, nil
	}

	return "", true, nil
}

// handleArrowUp moves selection up in the list.
func (fp *FuzzyPicker) handleArrowUp(state *pickerState) (result string, done bool, err error) {
	if state.selectedIdx > 0 {
		state.selectedIdx--

		if err := fp.updateDisplay(state); err != nil {
			return "", true, err
		}
	}

	return "", false, nil
}

// handleArrowDown moves selection down in the list.
func (fp *FuzzyPicker) handleArrowDown(state *pickerState) (result string, done bool, err error) {
	matches := fp.search(state.query)
	maxIdx := len(matches) - 1

	if maxIdx > maxDisplayLines-1 {
		maxIdx = maxDisplayLines - 1
	}

	if state.selectedIdx < maxIdx {
		state.selectedIdx++

		if err := fp.renderMatches(state.query, matches); err != nil {
			return "", true, err
		}

		if err := fp.highlightSelection(state.selectedIdx, matches); err != nil {
			return "", true, err
		}
	}

	return "", false, nil
}

// handleBackspace removes the last character from the query.
func (fp *FuzzyPicker) handleBackspace(state *pickerState) (result string, done bool, err error) {
	if state.query != "" {
		runes := []rune(state.query)
		if len(runes) > 0 {
			state.query = string(runes[:len(runes)-1])
		}

		state.selectedIdx = 0

		if err := fp.updateDisplay(state); err != nil {
			return "", true, err
		}
	}

	return "", false, nil
}

// handleClearQuery clears the entire query.
func (fp *FuzzyPicker) handleClearQuery(state *pickerState) (result string, done bool, err error) {
	state.query = ""
	state.selectedIdx = 0

	if err := fp.updateDisplay(state); err != nil {
		return "", true, err
	}

	return "", false, nil
}

// handleCharInput adds a character to the query.
func (fp *FuzzyPicker) handleCharInput(e core.KeyEvent, state *pickerState) (result string, done bool, err error) {
	if e.Key == 0 && e.Rune != 0 && e.Rune != '\n' {
		state.query += string(e.Rune)
		state.selectedIdx = 0

		if err := fp.updateDisplay(state); err != nil {
			return "", true, err
		}
	}

	return "", false, nil
}

// search returns the requests that match query. Spaces around the query are ignored,
// so a space typed after the last word of a request does not hide that request.
func (fp *FuzzyPicker) search(query string) []history.FuzzyMatch {
	return fp.history.FuzzySearch(strings.TrimSpace(query))
}

// updateDisplay performs a single fuzzy search and updates the display.
func (fp *FuzzyPicker) updateDisplay(state *pickerState) error {
	matches := fp.search(state.query)

	if err := fp.renderMatches(state.query, matches); err != nil {
		return err
	}

	return fp.highlightSelection(state.selectedIdx, matches)
}

// render displays the fuzzy picker interface with current query and matches.
func (fp *FuzzyPicker) render(query string) error {
	matches := fp.search(query)
	return fp.renderMatches(query, matches)
}

// lineWidth returns the number of columns a line of the picker may take. Every line must stay in one terminal row,
// because the picker counts lines to find its way back to the query.
func (fp *FuzzyPicker) lineWidth() int {
	columns := fp.width()
	if columns <= 0 {
		return math.MaxInt
	}

	// The last column is left for the cursor. A terminal has no room for it after a full row.
	return max(columns-1, 1)
}

// formatQueryLine returns the prompt and the query. If they take more than columns, only the end of the query is shown,
// where the cursor is. The prompt is left out if there is no room for the query after it.
func formatQueryLine(query string, columns int) string {
	if columns <= len(pickerPrompt) {
		return cutStart(query, columns)
	}

	return pickerPrompt + cutStart(query, columns-len(pickerPrompt))
}

// renderMatches displays the fuzzy picker interface with provided matches.
func (fp *FuzzyPicker) renderMatches(query string, matches []history.FuzzyMatch) error {
	// Move cursor to beginning and clear from cursor to end of screen
	output := "\r\033[K\033[J"

	columns := fp.lineWidth()
	queryLine := formatQueryLine(query, columns)

	// Show prompt and query
	output += queryLine + "\n"

	// Display up to maxDisplayLines matches
	displayCount := len(matches)
	if displayCount > maxDisplayLines {
		displayCount = maxDisplayLines
	}

	for i := 0; i < displayCount; i++ {
		match := matches[i]
		display := formatMatchLine(match, i == 0, columns)
		output += display + "\n"
	}

	// Show count if there are more matches
	if len(matches) > maxDisplayLines {
		output += fmt.Sprintf("\033[90m%s\033[0m\n", cutEnd(fmt.Sprintf("... and %d more", len(matches)-maxDisplayLines), columns))
	} else if len(matches) == 0 {
		output += fmt.Sprintf("\033[90m%s\033[0m\n", cutEnd("No matches", columns))
	}

	// Move cursor back to query line
	linesToMove := displayCount + 1
	if len(matches) > maxDisplayLines || len(matches) == 0 {
		linesToMove++
	}

	output += fmt.Sprintf("\033[%dA", linesToMove)
	output += "\r" + queryLine

	_, err := fmt.Fprint(fp.output, output)

	return err
}

// highlightSelection updates the display to show the selected item.
// The cursor must be at the end of the query, and it is there again afterwards.
func (fp *FuzzyPicker) highlightSelection(selectedIdx int, matches []history.FuzzyMatch) error {
	// Without matches, the first line under the query tells so and must stay.
	if len(matches) == 0 {
		return nil
	}

	// Save the cursor position and move to first match line
	output := "\0337\r\033[1B\033[K"

	columns := fp.lineWidth()

	displayCount := len(matches)
	if displayCount > maxDisplayLines {
		displayCount = maxDisplayLines
	}

	for i := 0; i < displayCount; i++ {
		if i > 0 {
			output += "\r\033[K"
		}

		match := matches[i]
		display := formatMatchLine(match, i == selectedIdx, columns)
		output += display

		if i < displayCount-1 {
			output += "\n"
		}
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
