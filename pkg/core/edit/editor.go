package edit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/repo/history"
)

type HistoryRepo interface {
	AddRequest(req string)
	PrevRequest() string
	NextRequest() string
	ResetPosition()
	Search(prefix string) string
	FuzzySearch(query string) []history.FuzzyMatch
}

const (
	PastingTimingThresholdInMicrosec = 250
	MacOSDeleteKey                   = 127
	// lineEndingGap is the longest time between the carriage return and the line feed of one pasted line ending.
	// Nobody presses Enter and then Ctrl+J that fast.
	lineEndingGap = 50 * time.Millisecond
	Bell          = "\a"
)

type Option func(*Editor)

type Editor struct {
	prevPressedTime time.Time
	history         HistoryRepo
	output          io.Writer
	ctx             context.Context
	input           <-chan core.KeyEvent
	content         *Content
	onOpen          func(io.Writer) error
	onClose         func(io.Writer) error
	buffer          *string
	fuzzyPicker     *FuzzyPicker
	// loaded is the text that was last put in the editor by something else than typing, such as the history.
	loaded string
	// bufferLoaded is the value loaded had when the text was moved to buffer.
	bufferLoaded string
	isSingleLine bool
	savesDrafts  bool
	// enterAddedLine tells that the last key was an Enter that added a line break.
	enterAddedLine bool
}

// NewEditor initializes a new instance of Editor for text editing tasks.
// It takes output of type io.Writer for writing, history of type HistoryRepo for request history,
// and isSingleLine of type bool to specify single-line mode.
// It returns a pointer to an initialized Editor structure.
func NewEditor(output io.Writer, hist HistoryRepo, isSingleLine bool, opts ...Option) *Editor {
	e := &Editor{
		history:         hist,
		content:         NewContent(),
		output:          output,
		prevPressedTime: time.Now(),
		isSingleLine:    isSingleLine,
		onOpen:          func(_ io.Writer) error { return nil },
		onClose:         func(_ io.Writer) error { return nil },
		fuzzyPicker:     NewFuzzyPicker(output, hist),
	}

	e.content.size = func() (columns, rows int) { return terminalSize(output) }

	for _, opt := range opts {
		opt(e)
	}

	return e
}

// SetInput sets the input channel for the Editor instance to process keyboard events.
// It takes a single parameter input of type <-chan core.KeyEvent.
// This method does not return any value.
func (ed *Editor) SetInput(input <-chan core.KeyEvent) {
	ed.input = input
	if ed.fuzzyPicker != nil {
		ed.fuzzyPicker.SetInput(input)
	}
}

// Edit processes keyboard input to manipulate and return the edited content.
// It takes a context ctx of type context.Context for cancellation and an initial buffer initBuffer of type string.
// It returns the final edited string content or an error if input is unavailable, keyboard stream is closed, or an interrupt occurs.
// However the editing ends, the text is cleared from the screen before the close hook runs.
// If ctx is cancelled because the connection ended, an editor with WithDraftSaving adds the unfinished text to the history.
func (ed *Editor) Edit(ctx context.Context, initBuffer string) (res string, err error) {
	// Store context for use in handlers
	ed.ctx = ctx

	if err := ed.onOpen(ed.output); err != nil {
		return "", fmt.Errorf("failed to execute open hook: %w", err)
	}

	defer func() {
		// An interrupt leaves the text on the screen, and the close hook expects the cursor where the open hook left it.
		_, _ = fmt.Fprint(ed.output, ed.content.Clear())

		if closeErr := ed.onClose(ed.output); err == nil && closeErr != nil {
			err = fmt.Errorf("failed to execute close hook: %w", closeErr)
		}
	}()

	ed.history.ResetPosition()
	ed.buffer = nil

	if _, err := fmt.Fprint(ed.output, ed.load(initBuffer)); err != nil {
		return "", fmt.Errorf("failed to write initial buffer: %w", err)
	}

	if ed.input == nil {
		return "", fmt.Errorf("input stream is not set")
	}

	for {
		select {
		case <-ctx.Done():
			ed.saveDraft()

			return "", core.ErrInterrupted
		case e, ok := <-ed.input:
			if !ok {
				return "", fmt.Errorf("keyboard stream was unexpectedly closed")
			}

			next, s, err := ed.handleKey(e)

			switch {
			case err != nil:
				return "", fmt.Errorf("failed to handle key event: %w", err)
			case next:
				continue
			default:
				return s, nil
			}
		}
	}
}

// handleKey processes a single keyboard event to modify the editor's content or control its behavior.
// It takes e of type core.KeyEvent, representing the pressed key and associated rune.
// It returns a boolean next indicating whether to continue processing, a string res for the result, and an error if any.
// It returns an error if the operation is interrupted or invalid input occurs.
func (ed *Editor) handleKey(e core.KeyEvent) (next bool, res string, err error) {
	endsLineEnding := ed.enterAddedLine && time.Since(ed.prevPressedTime) < lineEndingGap
	ed.enterAddedLine = false

	isPasting := ed.isPasting()

	// Redrawing a long text takes time, which must not count as a pause between the keys.
	defer func() { ed.prevPressedTime = time.Now() }()

	switch e.Key {
	case core.KeyAltBackspace:
		_, _ = fmt.Fprint(ed.output, ed.content.DeleteToPrevWord())
		return true, "", nil
	case core.KeyCtrlC, core.KeyCtrlD:
		return false, "", core.ErrInterrupted
	case core.KeyCtrlR:
		return ed.handleFuzzySearch()
	case core.KeyCtrlS:
		return false, ed.done(), nil
	case core.KeyEsc:
		if handleEscKey(e, ed) {
			return true, "", nil
		}

		return false, "", nil
	case core.KeyCtrlU:
		_, _ = fmt.Fprint(ed.output, ed.content.Clear())
	case core.KeySpace:
		_, _ = fmt.Fprint(ed.output, ed.content.InsertSymbol(' '))
	case core.KeyEnter:
		if ed.newLineOrDone(isPasting) {
			return false, ed.done(), nil
		}

		ed.enterAddedLine = true
	case core.KeyCtrlJ:
		// Windows line endings are a carriage return, which arrives as Enter, and a line feed: one line break together.
		if !ed.isSingleLine && !endsLineEnding {
			_, _ = fmt.Fprint(ed.output, ed.content.InsertSymbol('\n'))
		}
	case core.KeyBackspace, MacOSDeleteKey:
		_, _ = fmt.Fprint(ed.output, ed.content.RemovePrevSymbol())
	case core.KeyDelete:
		_, _ = fmt.Fprint(ed.output, ed.content.RemoveNextSymbol())
	case core.KeyArrowLeft:
		_, _ = fmt.Fprint(ed.output, ed.content.MovePositionLeft())
	case core.KeyArrowRight:
		_, _ = fmt.Fprint(ed.output, ed.content.MovePositionRight())
	case core.KeyArrowUp:
		ed.prevFromHistory()
	case core.KeyArrowDown:
		ed.nextFromHistory()
	case core.KeyTab:
		return ed.handleTabCompletion()
	case core.KeyHome:
		_, _ = fmt.Fprint(ed.output, ed.content.MoveToRowStart())
	case core.KeyEnd:
		_, _ = fmt.Fprint(ed.output, ed.content.MoveToRowEnd())
	case core.KeyCtrlL:
		return ed.handleClearScreen()
	default:
		if e.Key > 0 {
			return true, "", nil
		}

		if ed.isSingleLine && e.Rune == '\n' {
			return true, "", nil
		}

		_, _ = fmt.Fprint(ed.output, ed.content.InsertSymbol(e.Rune))
	}

	return true, "", nil
}

// handleEscKey handles specific key events triggered by pressing the Esc key or its combinations.
// It takes e of type core.KeyEvent, representing the key and associated rune, and ed of type *Editor for handling content operations.
// It returns a boolean indicating whether further handling of the key event is required.
// The function executes specific actions for combinations like Alt + Left, Alt + Right, and Alt + Delete.
// It returns false when Esc is pressed alone, clearing the editor content. Esc with other keys is ignored.
func handleEscKey(e core.KeyEvent, ed *Editor) bool {
	switch e.Rune {
	case 98: //nolint:mnd // Alt + Left
		_, _ = fmt.Fprint(ed.output, ed.content.MoveToPrevWord())
		return true
	case 102: //nolint:mnd // Alt + Right
		_, _ = fmt.Fprint(ed.output, ed.content.MoveToNextWord())
		return true
	case 100: //nolint:mnd // Alt + Delete
		_, _ = fmt.Fprint(ed.output, ed.content.DeleteToNextWord())
		return true
	case 0:
		// Esc
		_, _ = fmt.Fprint(ed.output, ed.content.Clear())
		return false
	default:
		// Esc + any other key is ignored
		return true
	}
}

// handleFuzzySearch launches the fuzzy search picker and handles the selection.
// It returns whether to continue processing, the result string, and an error if any.
func (ed *Editor) handleFuzzySearch() (next bool, res string, err error) {
	if ed.fuzzyPicker == nil {
		return true, "", nil
	}

	// Save current content
	currentContent := ed.content.String()

	// Launch fuzzy picker with the Edit context
	selected, pickErr := ed.fuzzyPicker.Pick(ed.ctx)

	if pickErr != nil && pickErr != core.ErrInterrupted {
		return false, "", fmt.Errorf("failed to pick from fuzzy search: %w", pickErr)
	}

	// If user selected something, replace content
	if selected != "" {
		_, _ = fmt.Fprint(ed.output, ed.load(selected))
	} else {
		// Restore original content
		_, _ = fmt.Fprint(ed.output, ed.content.ReplaceText(currentContent))
	}

	return true, "", nil
}

// handleTabCompletion performs word completion from history.
// It returns whether to continue processing, the result string, and an error if any.
func (ed *Editor) handleTabCompletion() (next bool, res string, err error) {
	curWord := ed.content.GetCurrentWord()

	match := ed.history.Search(curWord)
	if match == "" || match == curWord {
		return true, "", nil
	}

	diff := match[len(curWord):]

	for _, r := range diff {
		_, _ = fmt.Fprint(ed.output, ed.content.InsertSymbol(r))
	}

	return true, "", nil
}

// handleClearScreen clears the terminal screen and redraws the editor content.
// It returns whether to continue processing, the result string, and an error if any.
func (ed *Editor) handleClearScreen() (next bool, res string, err error) {
	content := ed.content.String()
	pos := ed.content.GetPosition()

	if _, err := fmt.Fprint(ed.output, ed.content.Clear()+core.ClearTerminal); err != nil {
		return false, "", fmt.Errorf("failed to clear terminal: %w", err)
	}

	if err := ed.onOpen(ed.output); err != nil {
		return false, "", fmt.Errorf("failed to execute open hook: %w", err)
	}

	if _, err := fmt.Fprint(ed.output, ed.content.ReplaceText(content)); err != nil {
		return false, "", fmt.Errorf("failed to write content: %w", err)
	}

	if _, err := fmt.Fprint(ed.output, ed.content.MoveToPosition(pos)); err != nil {
		return false, "", fmt.Errorf("failed to move to position: %w", err)
	}

	return true, "", nil
}

// done finalizes the editing process and clears the editor's content.
// It converts the current content to a request, clears it from the editor, and adds it to the history if non-empty.
// It returns the final request string. If the content is empty, it returns an empty string.
func (ed *Editor) done() string {
	req := ed.content.ToRequest()

	_, _ = fmt.Fprint(ed.output, ed.content.Clear())

	if req == "" {
		return req
	}

	ed.history.AddRequest(req)

	return req
}

// load replaces the text with one that the user did not type, and remembers it to tell later whether the user changed it.
// It takes text of type string, and returns what has to be written to the terminal.
func (ed *Editor) load(text string) string {
	ed.loaded = text

	return ed.content.ReplaceText(text)
}

// saveDraft adds the unfinished text to the history if the editor saves drafts and its context was cancelled
// because the connection ended. Text that was left with the up arrow and is still kept in the buffer is added too,
// before the text on the screen, which is then the first one to be recalled.
func (ed *Editor) saveDraft() {
	if !ed.savesDrafts || !errors.Is(context.Cause(ed.ctx), core.ErrConnectionEnded) {
		return
	}

	if ed.buffer != nil {
		ed.addDraft(*ed.buffer, ed.bufferLoaded)
	}

	ed.addDraft(ed.content.String(), ed.loaded)
}

// addDraft adds text to the history, without the spaces around it, unless it is empty or the same as loaded,
// the text it was made from.
func (ed *Editor) addDraft(text, loaded string) {
	draft := strings.TrimSpace(text)
	if draft == "" || draft == strings.TrimSpace(loaded) {
		return
	}

	ed.history.AddRequest(draft)
}

// prevFromHistory retrieves the previous request from the history and replaces the current content with it.
// It does not take any parameters.
// It prints a bell character if no previous history exists.
func (ed *Editor) prevFromHistory() {
	req := ed.history.PrevRequest()

	if req == "" {
		_, _ = fmt.Fprint(ed.output, Bell)
		return
	}

	if ed.buffer == nil {
		buf := ed.content.String()
		ed.buffer = &buf
		ed.bufferLoaded = ed.loaded
	}

	_, _ = fmt.Fprint(ed.output, ed.load(req))
}

// nextFromHistory retrieves the next request from the history and replaces the current content with it.
// It does not take any parameters.
// It prints a bell character if no next history exists.
func (ed *Editor) nextFromHistory() {
	req := ed.history.NextRequest()

	if req == "" && ed.buffer == nil {
		_, _ = fmt.Fprint(ed.output, Bell)
		return
	} else if req == "" {
		_, _ = fmt.Fprint(ed.output, ed.content.ReplaceText(*ed.buffer))
		ed.loaded = ed.bufferLoaded
		ed.buffer = nil

		return
	}

	_, _ = fmt.Fprint(ed.output, ed.load(req))
}

// newLineOrDone inserts a newline or marks the editing process as done based on input and editor state.
// It takes isPasting of type bool, indicating whether the input is a pasted sequence.
// It returns a boolean isDone, which is true if the editing process is complete.
// It returns true immediately if the editor is in single-line mode. When not pasting, it checks the last symbol to determine the result.
func (ed *Editor) newLineOrDone(isPasting bool) (isDone bool) {
	prev := ed.content.PrevSymbol()

	if ed.isSingleLine {
		return true
	}

	if isPasting {
		_, _ = fmt.Fprint(ed.output, ed.content.InsertSymbol('\n'))
		return false
	}

	isDone = prev != '\\'
	if !isDone {
		_, _ = fmt.Fprint(ed.output, ed.content.RemovePrevSymbol())
		_, _ = fmt.Fprint(ed.output, ed.content.InsertSymbol('\n'))

		return isDone
	}

	return isDone
}

// isPasting determines whether the user is pasting content based on the time interval between key presses.
// It does not take any parameters.
// It returns a boolean: true if the key press interval is less than the defined threshold, otherwise false.
func (ed *Editor) isPasting() bool {
	elapsed := time.Since(ed.prevPressedTime)
	ed.prevPressedTime = time.Now()

	return elapsed.Microseconds() < PastingTimingThresholdInMicrosec
}

// WithOpenHook sets the onOpen function for the Editor instance.
// It takes a function hook of type func(io.Writer) error.
// It returns an Option function to set the onOpen function.
func WithOpenHook(hook func(io.Writer) error) Option {
	return func(ed *Editor) {
		ed.onOpen = hook
	}
}

// WithCloseHook sets the onClose function for the Editor instance.
// It takes a function hook of type func(io.Writer) error.
// It returns an Option function to set the onClose function.
func WithCloseHook(hook func(io.Writer) error) Option {
	return func(ed *Editor) {
		ed.onClose = hook
	}
}

// WithDraftSaving makes the editor add the unfinished text to the history when the connection ends during the editing.
// The context given to Edit must then be cancelled with a cause that matches core.ErrConnectionEnded.
// It returns an Option function to turn the saving on.
func WithDraftSaving() Option {
	return func(ed *Editor) {
		ed.savesDrafts = true
	}
}

// WithPrompt sets the prompt that is in the same row as the beginning of the text. The onOpen function must write it too.
// It takes a prompt of type string, without escape codes and line breaks.
// It returns an Option function to set the prompt.
func WithPrompt(prompt string) Option {
	return func(ed *Editor) {
		ed.content.prompt = prompt
	}
}
