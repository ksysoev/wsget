package formater

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/TylerBrock/colorjson"
	"github.com/fatih/color"
)

// JSONFormat is a struct that contains two colorjson formatters for request and response.
type JSONFormat struct {
	request  *colorjson.Formatter
	response *colorjson.Formatter
}

// NewJSONFormat creates a new instance of JSONFormat and returns a pointer to it.
func NewJSONFormat() *JSONFormat {
	request := colorjson.NewFormatter()
	request.Indent = 2
	request.KeyColor = color.New(color.FgMagenta)
	request.StringColor = color.New(color.FgYellow)
	request.BoolColor = color.New(color.FgBlue)
	request.NumberColor = color.New(color.FgGreen)
	request.NullColor = color.New(color.FgRed)

	response := colorjson.NewFormatter()
	response.Indent = 2
	response.KeyColor = color.New(color.FgCyan)
	response.StringColor = color.New(color.FgYellow)
	response.BoolColor = color.New(color.FgBlue)
	response.NumberColor = color.New(color.FgGreen)
	response.NullColor = color.New(color.FgRed)

	return &JSONFormat{
		request:  request,
		response: response,
	}
}

// FormatRequest formats the given data as a JSON string using the request formatter.
func (jf *JSONFormat) FormatRequest(data any) (string, error) {
	return marshalColored(jf.request, data)
}

// FormatResponse formats the given data as a JSON string using the response formatter.
func (jf *JSONFormat) FormatResponse(data any) (string, error) {
	return marshalColored(jf.response, data)
}

// FormatForFile formats the given data as a JSON string using the default json package.
func (jf *JSONFormat) FormatForFile(data any) (string, error) {
	output, err := json.Marshal(data)
	if err != nil {
		return "", err
	}

	return string(output), nil
}

// marshalColored formats the given data with the given colorjson formatter.
func marshalColored(formatter *colorjson.Formatter, data any) (string, error) {
	escaped, err := escapeKeys(data)
	if err != nil {
		return "", err
	}

	output, err := formatter.Marshal(escaped)
	if err != nil {
		return "", err
	}

	return string(output), nil
}

// escapeKeys returns a copy of the given data with the object keys escaped as in JSON text.
// colorjson escapes string values, but writes keys between quotes as they are.
func escapeKeys(data any) (any, error) {
	switch v := data.(type) {
	case map[string]any:
		escaped := make(map[string]any, len(v))

		for key, value := range v {
			escapedKey, err := escapeKey(key)
			if err != nil {
				return nil, err
			}

			escaped[escapedKey], err = escapeKeys(value)
			if err != nil {
				return nil, err
			}
		}

		return escaped, nil
	case []any:
		escaped := make([]any, len(v))

		for i, value := range v {
			var err error

			escaped[i], err = escapeKeys(value)
			if err != nil {
				return nil, err
			}
		}

		return escaped, nil
	default:
		return data, nil
	}
}

// escapeKey returns the JSON text of the given key without the quotes around it.
// Unlike json.Marshal, it keeps <, > and & readable: they are valid in JSON as they are.
func escapeKey(key string) (string, error) {
	var buf strings.Builder

	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(key); err != nil {
		return "", fmt.Errorf("escape key %q: %w", key, err)
	}

	text := strings.TrimSuffix(buf.String(), "\n")

	return text[1 : len(text)-1], nil
}
