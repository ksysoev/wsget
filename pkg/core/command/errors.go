package command

import "fmt"

const errEmptyCommandMsg = "empty command"

type ErrUnknownCommand struct {
	Command string
}

func (e ErrUnknownCommand) Error() string {
	return "unknown command: " + e.Command
}

type ErrConnectionClosed struct{}

func (e ErrConnectionClosed) Error() string {
	return "connection closed"
}

type ErrTimeout struct{}

func (e ErrTimeout) Error() string {
	return "timeout"
}

type ErrUnsupportedMessageType struct {
	MsgType string
}

func (e ErrUnsupportedMessageType) Error() string {
	return "unsupported message type: " + e.MsgType
}

type ErrEmptyRequest struct{}

func (e ErrEmptyRequest) Error() string {
	return "empty request"
}

type ErrInvalidTimeout struct {
	Timeout string
}

func (e ErrInvalidTimeout) Error() string {
	return "invalid timeout: " + e.Timeout
}

type ErrEmptyCommand struct{}

func (e ErrEmptyCommand) Error() string {
	return errEmptyCommandMsg
}

type ErrEmptyMacro struct {
	MacroName string
}

func (e ErrEmptyMacro) Error() string {
	return "empty macro: " + e.MacroName
}

type ErrDuplicateMacro struct {
	MacroName string
}

func (e ErrDuplicateMacro) Error() string {
	return "duplicate macro: " + e.MacroName
}

type ErrUnsupportedVersion struct {
	Version string
}

func (e ErrUnsupportedVersion) Error() string {
	return "unsupported version: " + e.Version
}

type ErrInvalidRepeatCommand struct{}

func (e ErrInvalidRepeatCommand) Error() string {
	return "invalid repeat command"
}

// ErrInvalidBase64 is returned when the text of a binary request is not valid base64.
type ErrInvalidBase64 struct {
	Err error
}

// Error returns the message with the reason the text can't be decoded.
func (e ErrInvalidBase64) Error() string {
	return fmt.Sprintf("invalid base64: %v", e.Err)
}

// Unwrap returns the decoding error.
func (e ErrInvalidBase64) Unwrap() error {
	return e.Err
}
