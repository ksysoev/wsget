package formater

import (
	"encoding/json"
	"fmt"

	"github.com/ksysoev/wsget/pkg/core"
)

// Format is a struct that contains two formatters, one for text and one for JSON.
type Format struct {
	text *TextFormat
	json *JSONFormat
}

// NewFormat creates a new instance of Format struct.
func NewFormat() *Format {
	return &Format{
		text: NewTextFormat(),
		json: NewJSONFormat(),
	}
}

// FormatMessage formats the given WebSocket message based on its type and data.
// If a text message is a valid JSON, it will be formatted using the JSON formatter.
// Otherwise, it will be formatted using the text formatter.
// It returns an error if msgType is not a defined message type.
func (f *Format) FormatMessage(msgType core.MessageType, msgData string) (string, error) {
	if isBinary(msgType) {
		return f.formatTextMessage(msgType, msgData)
	}

	obj, ok := f.parseJSON(msgData)

	if !ok {
		return f.formatTextMessage(msgType, msgData)
	}

	return f.formatJSONMessage(msgType, obj)
}

// FormatForFile formats the given WebSocket message for a file.
// It first tries to parse the data of a text message as JSON, and if successful, formats it as JSON.
// If parsing fails or the message is binary, it formats the message data as plain text.
func (f *Format) FormatForFile(msgType core.MessageType, msgData string) (string, error) {
	if isBinary(msgType) {
		return f.text.FormatForFile(msgData)
	}

	obj, ok := f.parseJSON(msgData)

	if !ok {
		return f.text.FormatForFile(msgData)
	}

	return f.json.FormatForFile(obj)
}

// formatTextMessage formats the given WebSocket message data as text based on its type.
func (f *Format) formatTextMessage(msgType core.MessageType, data string) (string, error) {
	request, err := isRequest(msgType)
	if err != nil {
		return "", err
	}

	if request {
		return f.text.FormatRequest(data)
	}

	return f.text.FormatResponse(data)
}

// formatJSONMessage formats the given WebSocket message data as JSON based on its type.
func (f *Format) formatJSONMessage(msgType core.MessageType, data any) (string, error) {
	request, err := isRequest(msgType)
	if err != nil {
		return "", err
	}

	if request {
		return f.json.FormatRequest(data)
	}

	return f.json.FormatResponse(data)
}

// isRequest reports whether a message of the given type is a request, as opposed to a response.
// It returns an error if msgType is not a defined message type.
// The switch has no default branch on purpose: the exhaustive linter then flags
// a message type that is added to core without being handled here.
func isRequest(msgType core.MessageType) (bool, error) {
	switch msgType {
	case core.Request, core.RequestBinary:
		return true, nil
	case core.Response, core.ResponseBinary:
		return false, nil
	}

	return false, fmt.Errorf("unexpected message type: %s", msgType)
}

// isBinary reports whether the data of a message of the given type is base64 text.
// Such text can happen to be valid JSON, and formatting it as JSON would change the bytes it stands for.
// The switch has no default branch for the same reason as the one in isRequest.
func isBinary(msgType core.MessageType) bool {
	switch msgType {
	case core.RequestBinary, core.ResponseBinary:
		return true
	case core.Request, core.Response:
		return false
	}

	return false
}

// parseJSON parses the given string as JSON and returns the parsed object.
// If the string is not a valid JSON, it returns false as the second value.
func (f *Format) parseJSON(data string) (any, bool) {
	var obj any

	err := json.Unmarshal([]byte(data), &obj)
	if err != nil {
		return obj, false
	}

	return obj, true
}
