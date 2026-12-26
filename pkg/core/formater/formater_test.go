package formater

import (
	"testing"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/stretchr/testify/assert"
)

func TestFormat_FormatMessage(t *testing.T) {
	formater := NewFormat()

	formattedTextMsg, err := formater.FormatMessage(core.Request, "TestFormat_FormatMessage")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedTextMsg := "TestFormat_FormatMessage"
	if formattedTextMsg != expectedTextMsg {
		t.Errorf("Unexpected formatted message: %v", formattedTextMsg)
	}

	formattedJSONMsg, err := formater.FormatMessage(core.Response, `{"status": 200, "body": "TestFormat_FormatMessage"}`)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedJSONMsg := "{\n  \"body\": \"TestFormat_FormatMessage\",\n  \"status\": 200\n}"
	if formattedJSONMsg != expectedJSONMsg {
		t.Errorf("Unexpected formatted message: %v, wanted %v", formattedJSONMsg, expectedJSONMsg)
	}

	testString := `{"status": 200, "body": "TestFormat_FormatMessage"`

	formattedInvalidJSONMsg, err := formater.FormatMessage(core.Response, testString)
	if err != nil {
		t.Errorf("Expected to get no error, but got %v", err)
	}

	if formattedInvalidJSONMsg != testString {
		t.Errorf("Expected formated plain string, but got %v", formattedInvalidJSONMsg)
	}

	formattedUnknownMsg, err := formater.FormatMessage(core.MessageType(99), "unknown message type")
	if err == nil {
		t.Errorf("Expected error, but got nil")
	}

	if formattedUnknownMsg != "" {
		t.Errorf("Expected empty string, but got %v", formattedUnknownMsg)
	}
}

func TestFormat_FormatForFile(t *testing.T) {
	formater := NewFormat()

	formattedTextMsg, err := formater.FormatForFile(core.Request, "TestFormat_FormatForFile")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedTextMsg := "TestFormat_FormatForFile"
	if formattedTextMsg != expectedTextMsg {
		t.Errorf("Unexpected formatted message: %v", formattedTextMsg)
	}

	formattedJSONMsg, err := formater.FormatForFile(core.Response, `{"status": 200, "body": "TestFormat_FormatForFile"}`)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedJSONMsg := `{"body":"TestFormat_FormatForFile","status":200}`
	if formattedJSONMsg != expectedJSONMsg {
		t.Errorf("Unexpected formatted message: %v", formattedJSONMsg)
	}

	formattedInvalidJSONMsg, err := formater.FormatForFile(core.Response, `{"status": 200, "body": "TestFormat_FormatForFile"`)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedInvalidJSONMsg := "{\"status\": 200, \"body\": \"TestFormat_FormatForFile\""
	if formattedInvalidJSONMsg != expectedInvalidJSONMsg {
		t.Errorf("Unexpected formatted message: %v", formattedInvalidJSONMsg)
	}
}

func TestFormat_JSONLookingData(t *testing.T) {
	formater := NewFormat()

	// Every text here is both valid base64 and valid JSON.
	tests := []struct {
		name        string
		data        string
		wantMessage string
		wantFile    string
		msgType     core.MessageType
	}{
		{name: "binary response, exponent", msgType: core.ResponseBinary, data: "1e10", wantMessage: "1e10", wantFile: "1e10"},
		{name: "binary request, exponent", msgType: core.RequestBinary, data: "1e10", wantMessage: "1e10", wantFile: "1e10"},
		{
			name:        "binary response, long number",
			msgType:     core.ResponseBinary,
			data:        "12345678901234567890",
			wantMessage: "12345678901234567890",
			wantFile:    "12345678901234567890",
		},
		{name: "text response", msgType: core.Response, data: "1e10", wantMessage: "10000000000", wantFile: "10000000000"},
		{name: "text request", msgType: core.Request, data: "1e10", wantMessage: "10000000000", wantFile: "10000000000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message, err := formater.FormatMessage(tt.msgType, tt.data)
			assert.NoError(t, err)
			assert.Equal(t, tt.wantMessage, message)

			file, err := formater.FormatForFile(tt.msgType, tt.data)
			assert.NoError(t, err)
			assert.Equal(t, tt.wantFile, file)
		})
	}
}

func TestFormat_formatTextMessage(t *testing.T) {
	formater := NewFormat()

	requestData := "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n"

	formattedRequestMsg, err := formater.formatTextMessage(core.Request, requestData)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedRequestMsg := "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n"
	if formattedRequestMsg != expectedRequestMsg {
		t.Errorf("Unexpected formatted message: %v", formattedRequestMsg)
	}

	// Test response message formatting
	responseData := "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\nHello, world!"

	formattedResponseMsg, err := formater.formatTextMessage(core.Response, responseData)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedResponseMsg := "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\nHello, world!"
	if formattedResponseMsg != expectedResponseMsg {
		t.Errorf("Unexpected formatted message: %v", formattedResponseMsg)
	}

	unknownData := "Hello, world!"

	formattedUnknownMsg, err := formater.formatTextMessage(core.MessageType(99), unknownData)
	if err == nil {
		t.Errorf("Expected error, but got nil")
	}

	if formattedUnknownMsg != "" {
		t.Errorf("Expected empty string, but got %v", formattedUnknownMsg)
	}
}

func TestFormat_formatJSONMessage(t *testing.T) {
	formater := NewFormat()

	// Test request message formatting as JSON
	requestData := map[string]interface{}{
		"status": "200",
		"body":   "Hello, world!",
	}

	formattedRequestMsg, err := formater.formatJSONMessage(core.Request, requestData)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedRequestMsg := "{\n  \"body\": \"Hello, world!\",\n  \"status\": \"200\"\n}"

	if formattedRequestMsg != expectedRequestMsg {
		t.Errorf("Unexpected formatted message: %v", formattedRequestMsg)
	}

	// Test response message formatting as JSON
	responseData := map[string]interface{}{
		"status": "200",
		"body":   "Hello, world!",
	}

	formattedResponseMsg, err := formater.formatJSONMessage(core.Response, responseData)
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	expectedResponseMsg := "{\n  \"body\": \"Hello, world!\",\n  \"status\": \"200\"\n}"
	if formattedResponseMsg != expectedResponseMsg {
		t.Errorf("Unexpected formatted message: %v", formattedResponseMsg)
	}

	// Test unknown message type
	unknownData := "Hello, world!"

	formattedUnknownMsg, err := formater.formatJSONMessage(core.MessageType(99), unknownData)
	if err == nil {
		t.Errorf("Expected error, but got nil")
	}

	if formattedUnknownMsg != "" {
		t.Errorf("Expected empty string, but got %v", formattedUnknownMsg)
	}
}

func TestFormat_formatJSONMessage_BinaryTypes(t *testing.T) {
	formater := NewFormat()

	data := map[string]interface{}{
		"status": "200",
		"body":   "Hello, world!",
	}

	expectedMsg := "{\n  \"body\": \"Hello, world!\",\n  \"status\": \"200\"\n}"

	formattedRequestBinary, err := formater.formatJSONMessage(core.RequestBinary, data)
	assert.NoError(t, err)
	assert.Equal(t, expectedMsg, formattedRequestBinary)

	formattedResponseBinary, err := formater.formatJSONMessage(core.ResponseBinary, data)
	assert.NoError(t, err)
	assert.Equal(t, expectedMsg, formattedResponseBinary)
}

func TestFormat_parseJSON(t *testing.T) {
	formater := NewFormat()

	// Test valid JSON parsing
	validJSON := `{"status": 200, "body": "Hello, world!"}`

	parsedValidJSON, ok := formater.parseJSON(validJSON)
	if !ok {
		t.Errorf("Expected true, but got false")
	}

	expectedValidJSON := map[string]interface{}{
		"status": 200.0,
		"body":   "Hello, world!",
	}

	assert.Equal(t, expectedValidJSON, parsedValidJSON)

	// Test invalid JSON parsing
	invalidJSON := `{"status": 200, "body": "Hello, world!"`

	parsedInvalidJSON, ok := formater.parseJSON(invalidJSON)

	assert.False(t, ok)
	assert.Nil(t, parsedInvalidJSON)
}

func TestFormat_UnexpectedTextMessageType(t *testing.T) {
	formater := NewFormat()

	_, err := formater.formatTextMessage(core.MessageType(99), "test")
	assert.EqualError(t, err, "unexpected message type: Not defined")
}

func TestFormat_UnexpectedJSONMessageType(t *testing.T) {
	formater := NewFormat()

	testData := map[string]interface{}{
		"test": "data",
	}

	_, err := formater.formatJSONMessage(core.MessageType(99), testData)
	assert.EqualError(t, err, "unexpected message type: Not defined")
}

func TestFormatMessage_UnexpectedType(t *testing.T) {
	formater := NewFormat()

	// Test with text data
	_, err := formater.FormatMessage(core.MessageType(99), "test")
	assert.EqualError(t, err, "unexpected message type: Not defined")

	// Test with JSON data
	_, err = formater.FormatMessage(core.MessageType(99), `{"test": "data"}`)
	assert.EqualError(t, err, "unexpected message type: Not defined")
}

func TestJSONFormat_FormatRequest(t *testing.T) {
	jsonFormat := NewJSONFormat()

	tests := []struct {
		name   string
		data   any
		expect string
	}{
		{
			name: "Valid data",
			data: map[string]interface{}{
				"test": "data",
			},
			expect: "test",
		},
		{
			name:   "Simple string",
			data:   "test string",
			expect: "test string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := jsonFormat.FormatRequest(tt.data)
			assert.NoError(t, err)
			assert.Contains(t, result, tt.expect)
		})
	}
}

func TestJSONFormat_FormatResponse(t *testing.T) {
	jsonFormat := NewJSONFormat()

	tests := []struct {
		name   string
		data   any
		expect string
	}{
		{
			name: "Valid data",
			data: map[string]interface{}{
				"status": 200,
				"body":   "OK",
			},
			expect: "status",
		},
		{
			name:   "Simple string",
			data:   "response",
			expect: "response",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := jsonFormat.FormatResponse(tt.data)
			assert.NoError(t, err)
			assert.Contains(t, result, tt.expect)
		})
	}
}

func TestJSONFormat_FormatForFile(t *testing.T) {
	jsonFormat := NewJSONFormat()

	tests := []struct {
		data        any
		name        string
		expectError bool
	}{
		{
			name: "Valid data",
			data: map[string]interface{}{
				"test": "data",
			},
			expectError: false,
		},
		{
			name:        "Invalid data (channel type)",
			data:        make(chan int),
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := jsonFormat.FormatForFile(tt.data)
			if tt.expectError {
				assert.Error(t, err)
				assert.Empty(t, result)
			} else {
				assert.NoError(t, err)
				assert.NotEmpty(t, result)
			}
		})
	}
}
