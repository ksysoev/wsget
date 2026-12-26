package edit

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"testing"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/repo/history"
	"github.com/stretchr/testify/assert"
)

// errConnectionLost is the cause of a context that was cancelled because the connection ended.
var errConnectionLost = fmt.Errorf("lost: %w", core.ErrConnectionEnded)

// typed returns the key events of a user who types text.
func typed(text string) []core.KeyEvent {
	events := make([]core.KeyEvent, 0, len(text))
	for _, r := range text {
		events = append(events, core.KeyEvent{Rune: r})
	}

	return events
}

// pressed returns the key events of a user who presses the special keys.
func pressed(keys ...core.Key) []core.KeyEvent {
	events := make([]core.KeyEvent, 0, len(keys))
	for _, key := range keys {
		events = append(events, core.KeyEvent{Key: key})
	}

	return events
}

// newDraftHistory returns a history with the requests "older" and "newer".
func newDraftHistory(t *testing.T) *history.History {
	t.Helper()

	hist := history.NewHistory(filepath.Join(t.TempDir(), "history"))
	hist.AddRequest("older")
	hist.AddRequest("newer")

	return hist
}

// recall returns all the requests in hist, in the order the up arrow shows them.
func recall(hist *history.History) []string {
	var requests []string

	hist.ResetPosition()

	for req := hist.PrevRequest(); req != ""; req = hist.PrevRequest() {
		requests = append(requests, req)
	}

	return requests
}

// editUntil runs edit while the user presses keys and then end is called. It returns the error of edit.
func editUntil(
	setInput func(<-chan core.KeyEvent),
	edit func(context.Context, string) (string, error),
	initBuffer string,
	keys []core.KeyEvent,
	end func(chan<- core.KeyEvent, context.CancelCauseFunc),
) error {
	// Unbuffered, so the editor has taken all the keys when the end comes.
	input := make(chan core.KeyEvent)
	setInput(input)

	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	go func() {
		for _, key := range keys {
			input <- key
		}

		end(input, cancel)
	}()

	_, err := edit(ctx, initBuffer)

	return err
}

// loseConnection ends the editing the way a lost connection does.
func loseConnection(_ chan<- core.KeyEvent, cancel context.CancelCauseFunc) {
	cancel(errConnectionLost)
}

func TestEdit_ConnectionEndSavesDraft(t *testing.T) {
	up, down := pressed(core.KeyArrowUp), pressed(core.KeyArrowDown)

	tests := []struct {
		name       string
		initBuffer string
		keys       [][]core.KeyEvent
		// want is what is added to the history, in the order the up arrow shows it.
		want []string
	}{
		{name: "typed text", keys: [][]core.KeyEvent{typed("draft")}, want: []string{"draft"}},
		{name: "several lines", keys: [][]core.KeyEvent{typed("a\nb")}, want: []string{"a\nb"}},
		{name: "spaces around the text", keys: [][]core.KeyEvent{typed(" draft ")}, want: []string{"draft"}},
		{name: "no text"},
		{name: "only spaces", keys: [][]core.KeyEvent{pressed(core.KeySpace, core.KeySpace)}},
		{name: "cleared text", keys: [][]core.KeyEvent{typed("draft"), pressed(core.KeyCtrlU)}},
		{name: "unchanged initial text", initBuffer: "macro text"},
		{name: "changed initial text", initBuffer: "macro", keys: [][]core.KeyEvent{typed("!")}, want: []string{"macro!"}},
		{name: "unchanged recalled text", keys: [][]core.KeyEvent{up, up}},
		{name: "changed recalled text", keys: [][]core.KeyEvent{up, up, typed("!")}, want: []string{"older!"}},
		{name: "typed text before a recalled one", keys: [][]core.KeyEvent{typed("draft"), up, up}, want: []string{"draft"}},
		{
			name: "typed text before a changed recalled one",
			keys: [][]core.KeyEvent{typed("draft"), up, typed("!")},
			want: []string{"newer!", "draft"},
		},
		{name: "typed text after going up and down", keys: [][]core.KeyEvent{typed("draft"), up, down}, want: []string{"draft"}},
		{name: "initial text before a recalled one", initBuffer: "macro text", keys: [][]core.KeyEvent{up}},
		{name: "initial text after going up and down", initBuffer: "macro text", keys: [][]core.KeyEvent{up, down}},
		{
			name: "typed text before an open search",
			keys: [][]core.KeyEvent{typed("draft"), pressed(core.KeyCtrlR), typed("old")},
			want: []string{"draft"},
		},
		{
			name: "typed text after a closed search",
			keys: [][]core.KeyEvent{typed("draft"), pressed(core.KeyCtrlR, core.KeyEsc)},
			want: []string{"draft"},
		},
		{name: "unchanged text found by a search", keys: [][]core.KeyEvent{pressed(core.KeyCtrlR), typed("old"), pressed(core.KeyEnter)}},
		{
			name: "text after the screen was cleared",
			keys: [][]core.KeyEvent{typed("draft"), pressed(core.KeyCtrlL)},
			want: []string{"draft"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hist := newDraftHistory(t)
			editor := NewEditor(io.Discard, hist, false, WithDraftSaving())

			var keys []core.KeyEvent
			for _, part := range tt.keys {
				keys = append(keys, part...)
			}

			err := editUntil(editor.SetInput, editor.Edit, tt.initBuffer, keys, loseConnection)

			assert.Equal(t, core.ErrInterrupted, err)
			assert.Equal(t, append(tt.want, "newer", "older"), recall(hist))
		})
	}
}

func TestEdit_OtherEndsDoNotSaveDraft(t *testing.T) {
	press := func(key core.Key) func(chan<- core.KeyEvent, context.CancelCauseFunc) {
		return func(input chan<- core.KeyEvent, _ context.CancelCauseFunc) { input <- core.KeyEvent{Key: key} }
	}

	tests := []struct {
		end  func(chan<- core.KeyEvent, context.CancelCauseFunc)
		name string
	}{
		{name: "Esc", end: press(core.KeyEsc)},
		{name: "Ctrl+C", end: press(core.KeyCtrlC)},
		{name: "Ctrl+D", end: press(core.KeyCtrlD)},
		{name: "signal", end: func(_ chan<- core.KeyEvent, cancel context.CancelCauseFunc) { cancel(nil) }},
		{name: "keyboard failure", end: func(_ chan<- core.KeyEvent, cancel context.CancelCauseFunc) { cancel(assert.AnError) }},
		{name: "closed keyboard", end: func(input chan<- core.KeyEvent, _ context.CancelCauseFunc) { close(input) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hist := newDraftHistory(t)
			editor := NewEditor(io.Discard, hist, false, WithDraftSaving())

			_ = editUntil(editor.SetInput, editor.Edit, "", typed("draft"), tt.end)

			assert.Equal(t, []string{"newer", "older"}, recall(hist))
		})
	}
}

func TestMultiMode_ConnectionEndSavesDraft(t *testing.T) {
	saved := []string{"newer", "older"}
	withDraft := []string{"draft", "newer", "older"}

	tests := []struct {
		edit                      func(m *MultiMode) func(context.Context, string) (string, error)
		name                      string
		wantReq, wantCmd, wantBin []string
	}{
		{
			name:    "request editor",
			edit:    func(m *MultiMode) func(context.Context, string) (string, error) { return m.Edit },
			wantReq: withDraft, wantCmd: saved, wantBin: saved,
		},
		{
			name:    "binary editor",
			edit:    func(m *MultiMode) func(context.Context, string) (string, error) { return m.BinaryEdit },
			wantReq: saved, wantCmd: saved, wantBin: withDraft,
		},
		{
			name:    "command line",
			edit:    func(m *MultiMode) func(context.Context, string) (string, error) { return m.CommandMode },
			wantReq: saved, wantCmd: saved, wantBin: saved,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, cmd, bin := newDraftHistory(t), newDraftHistory(t), newDraftHistory(t)
			multiMode := NewMultiMode(io.Discard, req, cmd, bin)

			err := editUntil(multiMode.SetInput, tt.edit(multiMode), "", typed("draft"), loseConnection)

			assert.Equal(t, core.ErrInterrupted, err)
			assert.Equal(t, tt.wantReq, recall(req))
			assert.Equal(t, tt.wantCmd, recall(cmd))
			assert.Equal(t, tt.wantBin, recall(bin))
		})
	}
}
