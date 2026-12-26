package formater

import (
	"github.com/fatih/color"
	"github.com/ksysoev/wsget/pkg/terminal"
)

// TextFormat is a struct that holds the color for request and response
type TextFormat struct {
	request  *color.Color
	response *color.Color
	// escapeControls tells that requests and responses are shown with their control characters escaped.
	escapeControls bool
}

// NewTextFormat creates a new instance of TextFormat.
// escapeControls tells whether FormatRequest and FormatResponse escape control characters.
func NewTextFormat(escapeControls bool) *TextFormat {
	return &TextFormat{
		request:        color.New(color.FgMagenta),
		response:       color.New(color.FgCyan),
		escapeControls: escapeControls,
	}
}

// FormatRequest formats the request data and returns it as a string
func (tf *TextFormat) FormatRequest(data string) (string, error) {
	return tf.format(tf.request, data), nil
}

// FormatResponse formats the response data and returns it as a string
func (tf *TextFormat) FormatResponse(data string) (string, error) {
	return tf.format(tf.response, data), nil
}

// format returns data in the given color. The color itself is made of control characters, so data is escaped first.
func (tf *TextFormat) format(c *color.Color, data string) string {
	if tf.escapeControls {
		data = terminal.EscapeControls(data)
	}

	return c.Sprintf("%s", data)
}

// FormatForFile formats the data for file and returns it as a string
func (tf *TextFormat) FormatForFile(data string) (string, error) {
	return data, nil
}
