package core

type Key uint16

type KeyEvent struct {
	Key  Key
	Rune rune
}

// IsAlt reports whether the event is a character pressed together with Alt, which has KeyEsc as its key.
// Esc alone has no character.
func (e KeyEvent) IsAlt() bool {
	return e.Key == KeyEsc && e.Rune != 0
}

const (
	KeyEsc          Key = 27
	KeyCtrlB        Key = 2
	KeyCtrlC        Key = 3
	KeyCtrlD        Key = 4
	KeyCtrlJ        Key = 10 // also a line feed in pasted text
	KeyEnter        Key = 13
	KeyCtrlS        Key = 19
	KeyCtrlU        Key = 21
	KeySpace        Key = 32
	KeyAltBackspace Key = 23
	KeyBackspace    Key = 8
	MacBackspace2   Key = 127
	KeyDelete       Key = 65522
	KeyArrowLeft    Key = 65515
	KeyArrowRight   Key = 65514
	KeyArrowUp      Key = 65517
	KeyArrowDown    Key = 65516
	KeyTab          Key = 9
	KeyHome         Key = 65521
	KeyEnd          Key = 65520
	KeyCtrlL        Key = 12
	KeyCtrlR        Key = 18
)
