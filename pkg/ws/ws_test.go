package ws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func createEchoWSHandler() http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() {
			_ = c.Close(websocket.StatusNormalClosure, "")
		}()

		for {
			_, wsr, err := c.Reader(r.Context())
			if err != nil {
				if err == io.EOF {
					return
				}

				return
			}

			wsw, err := c.Writer(r.Context(), websocket.MessageText)
			if err != nil {
				return
			}

			if _, err := io.Copy(wsw, wsr); err != nil {
				return
			}

			if err := wsw.Close(); err != nil {
				return
			}
		}
	})
}

func TestConnection_HandleMessage(t *testing.T) {
	tests := []struct {
		name       string
		msgContent string
		msgType    websocket.MessageType
		expectErr  bool
		isBinary   bool
	}{
		{
			name:       "Successful binary message",
			msgType:    websocket.MessageBinary,
			msgContent: "",
			isBinary:   true,
			expectErr:  false,
		},
		{
			name:       "Successful text message",
			msgType:    websocket.MessageText,
			msgContent: "",
			isBinary:   false,
			expectErr:  false,
		},
		{
			name:      "Read error occurs",
			msgType:   websocket.MessageText,
			isBinary:  false,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgReader := NewMockreader(t)

			if tt.expectErr {
				msgReader.On("Read", mock.Anything).Return(0, assert.AnError)
			} else {
				msgReader.On("Read", mock.Anything).Return(0, io.EOF)
			}

			conn := &Connection{
				onMessage: func(_ context.Context, data []byte, isBinary bool) {
					if tt.msgContent != "" {
						assert.Equal(t, tt.msgContent, string(data))
					}

					assert.Equal(t, tt.isBinary, isBinary)
				},
			}

			err := conn.handleMessage(context.Background(), tt.msgType, msgReader)

			if tt.expectErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		options   *Options
		name      string
		url       string
		wantError bool
	}{
		{
			name: "Valid URL without headers",
			url:  "ws://localhost:8080",
			options: &Options{
				Headers: []string{},
			},
			wantError: false,
		},
		{
			name: "Valid URL with headers",
			url:  "ws://localhost:8080",
			options: &Options{
				Headers: []string{"Authorization: Bearer token"},
			},
			wantError: false,
		},
		{
			name: "Header value containing colons",
			url:  "ws://localhost:8080",
			options: &Options{
				Headers: []string{"Authorization: Bearer abc:def"},
			},
			wantError: false,
		},
		{
			name: "Header value with multiple colons",
			url:  "ws://localhost:8080",
			options: &Options{
				Headers: []string{"X-Custom: value:with:colons"},
			},
			wantError: false,
		},
		{
			name:      "Invalid URL format",
			url:       "invalid_url" + string(rune(0)),
			options:   &Options{},
			wantError: true,
		},
		{
			name: "Headers with incorrect format",
			url:  "ws://localhost:8080",
			options: &Options{
				Headers: []string{"X-Test"},
			},
			wantError: true,
		},
		{
			name:      "Empty URL",
			url:       "",
			options:   &Options{},
			wantError: true,
		},
		{
			name:      "Nil options treated as defaults",
			url:       "ws://localhost:8080",
			options:   nil,
			wantError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.url, tt.options)
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestNew_InvalidHeader(t *testing.T) {
	tests := []struct {
		name   string
		header string
	}{
		{name: "no colon", header: "Authorization Bearer SECRET"},
		{name: "colon only in the credentials", header: "Authorization Basic SECRET:x"},
		{name: "no name", header: ": SECRET"},
		{name: "name with a character that is not ASCII", header: "Authorizatión: SECRET"},
		{name: "only the secret", header: "SECRET"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New("ws://localhost:8080", &Options{Headers: []string{"X-Valid: 1", tt.header}})

			assert.Nil(t, conn)
			assert.EqualError(t, err, `invalid header: it must look like "Name: value"`)
		})
	}
}

func TestNew_MultilineHeader(t *testing.T) {
	tests := []struct {
		name   string
		header string
	}{
		{name: "in the value", header: "Authorization: Bearer\nSECRET"},
		{name: "carriage return", header: "Authorization: Bearer\rSECRET"},
		{name: "second header", header: "Authorization: SECRET\r\nX-Other: 1"},
		{name: "at the end", header: "Authorization: SECRET\n"},
		{name: "in the name", header: "\nAuthorization: SECRET"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New("ws://localhost:8080", &Options{Headers: []string{"X-Valid: 1", tt.header}})

			assert.Nil(t, conn)
			assert.EqualError(t, err, "invalid header: it must not contain a line break")
		})
	}
}

func TestNew_EmptyHeaderIsIgnored(t *testing.T) {
	conn, err := New("ws://localhost:8080", &Options{Headers: []string{"", "X-Valid: 1", ""}})

	require.NoError(t, err)
	assert.Equal(t, http.Header{"X-Valid": {"1"}}, conn.opts.HTTPHeader)
}

func TestNew_HeaderName(t *testing.T) {
	const symbols = "X-1!#$%&'*+.^_`|~"

	conn, err := New("ws://localhost:8080", &Options{Headers: []string{symbols + ": a", " X-Spaces : b"}})

	require.NoError(t, err)
	assert.Equal(t, "a", conn.opts.HTTPHeader.Get(symbols))
	assert.Equal(t, "b", conn.opts.HTTPHeader.Get("X-Spaces"))
}

func TestNew_UserAgent(t *testing.T) {
	tests := []struct {
		name              string
		userAgent         string
		expectedUserAgent string
		headers           []string
	}{
		{
			name:              "Custom user agent is set",
			userAgent:         "wsget/1.0.0",
			expectedUserAgent: "wsget/1.0.0",
		},
		{
			name:              "Empty user agent leaves header empty",
			userAgent:         "",
			expectedUserAgent: "",
		},
		{
			name:              "User header overrides user agent",
			userAgent:         "wsget/1.0.0",
			headers:           []string{"User-Agent: custom-agent"},
			expectedUserAgent: "custom-agent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New("ws://localhost:8080", &Options{
				UserAgent: tt.userAgent,
				Headers:   tt.headers,
			})
			assert.NoError(t, err)
			assert.Equal(t, tt.expectedUserAgent, conn.opts.HTTPHeader.Get("User-Agent"))
		})
	}
}

func TestNew_MultipleValuesForSameHeader(t *testing.T) {
	conn, err := New("ws://localhost:8080", &Options{
		Headers: []string{"Cookie: a=1", "Cookie: b=2"},
	})

	assert.NoError(t, err)
	assert.Equal(t, []string{"a=1", "b=2"}, conn.opts.HTTPHeader["Cookie"])
}

func TestNew_HeaderValueWithColons(t *testing.T) {
	tests := []struct {
		name          string
		headerInput   string
		expectedName  string
		expectedValue string
	}{
		{
			name:          "Bearer token with colon in value",
			headerInput:   "Authorization: Bearer abc:def",
			expectedName:  "Authorization",
			expectedValue: "Bearer abc:def",
		},
		{
			name:          "Header value with multiple colons",
			headerInput:   "X-Custom: value:with:colons",
			expectedName:  "X-Custom",
			expectedValue: "value:with:colons",
		},
		{
			name:          "Simple header without colons in value",
			headerInput:   "Authorization: Bearer token",
			expectedName:  "Authorization",
			expectedValue: "Bearer token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New("ws://localhost:8080", &Options{
				Headers: []string{tt.headerInput},
			})

			assert.NoError(t, err)
			assert.Equal(t, tt.expectedValue, conn.opts.HTTPHeader.Get(tt.expectedName))
		})
	}
}

func TestConnection_Connect_UserAgent(t *testing.T) {
	receivedUA := make(chan string, 1)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedUA <- r.Header.Get("User-Agent")

		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	}))
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String(), &Options{
		UserAgent: "wsget/1.2.3",
	})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	wg := &sync.WaitGroup{}
	wg.Add(1)

	go func() {
		defer wg.Done()

		_ = conn.Connect(context.Background())
	}()

	select {
	case ua := <-receivedUA:
		assert.Equal(t, "wsget/1.2.3", ua)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for user agent")
	}

	_ = conn.Close()

	wg.Wait()
}

func TestSetOnMessage(t *testing.T) {
	tests := []struct {
		initialFunc  func(context.Context, []byte, bool)
		newFunc      func(context.Context, []byte, bool)
		expectedFunc func(context.Context, []byte, bool)
		name         string
	}{
		{
			name:         "Set new simple function",
			initialFunc:  nil,
			newFunc:      func(_ context.Context, _ []byte, _ bool) {},
			expectedFunc: func(_ context.Context, _ []byte, _ bool) {},
		},
		{
			name:         "Set nil function",
			initialFunc:  func(_ context.Context, _ []byte, _ bool) {},
			newFunc:      nil,
			expectedFunc: nil,
		},
		{
			name: "Replace existing function",
			initialFunc: func(_ context.Context, _ []byte, _ bool) {
				fmt.Println("Old")
			},
			newFunc: func(_ context.Context, _ []byte, _ bool) {
				fmt.Println("New")
			},
			expectedFunc: func(_ context.Context, _ []byte, _ bool) {
				fmt.Println("New")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := &Connection{}
			conn.SetOnMessage(tt.initialFunc)
			conn.SetOnMessage(tt.newFunc)

			if tt.expectedFunc == nil {
				assert.Nil(t, conn.onMessage)
			} else {
				assert.NotNil(t, conn.onMessage)
			}
		})
	}
}

func TestConnection_Hostname(t *testing.T) {
	tests := []struct {
		name         string
		url          string
		expectedHost string
	}{
		{
			name:         "Valid URL with port",
			url:          "ws://localhost:8080",
			expectedHost: "localhost",
		},
		{
			name:         "Valid URL without port",
			url:          "ws://example.com",
			expectedHost: "example.com",
		},
		{
			name:         "IPv4 address",
			url:          "ws://127.0.0.1:8080",
			expectedHost: "127.0.0.1",
		},
		{
			name:         "IPv6 address",
			url:          "ws://[::1]:8080",
			expectedHost: "::1",
		},
		{
			name:         "URL with subdomain",
			url:          "ws://api.example.com",
			expectedHost: "api.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(tt.url)
			assert.NoError(t, err)

			conn := &Connection{url: u}
			host := conn.Hostname()

			assert.Equal(t, tt.expectedHost, host)
		})
	}
}

func TestHandleError_Closure(t *testing.T) {
	tests := []struct {
		err        error
		name       string
		wantClosed bool
		wantNormal bool
	}{
		{
			name:       "normal closure",
			err:        websocket.CloseError{Code: websocket.StatusNormalClosure},
			wantClosed: true,
			wantNormal: true,
		},
		{
			name:       "wrapped normal closure",
			err:        fmt.Errorf("failed to get reader: %w", websocket.CloseError{Code: websocket.StatusNormalClosure}),
			wantClosed: true,
			wantNormal: true,
		},
		{
			name:       "closure without a status code",
			err:        websocket.CloseError{Code: websocket.StatusNoStatusRcvd},
			wantClosed: true,
			wantNormal: true,
		},
		{name: "going away closure", err: websocket.CloseError{Code: websocket.StatusGoingAway}},
		{name: "abnormal closure", err: websocket.CloseError{Code: websocket.StatusInternalError}},
		{name: "EOF", err: io.EOF, wantClosed: true},
		{name: "closed network connection", err: net.ErrClosed, wantClosed: true},
		{name: "broken pipe", err: syscall.EPIPE, wantClosed: true},
		{name: "unexpected error", err: errors.New("unexpected error")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handleError(tt.err)

			assert.Error(t, err)
			assert.Equal(t, tt.wantClosed, errors.Is(err, ErrConnectionClosed))
			assert.Equal(t, tt.wantNormal, errors.Is(err, ErrNormalClosure))
		})
	}
}

func TestConnection_HandleError(t *testing.T) {
	tests := []struct {
		err   error
		name  string
		isNil bool
	}{
		{
			name:  "Context canceled error",
			err:   context.Canceled,
			isNil: true,
		},
		{
			name:  "IO EOF error",
			err:   io.EOF,
			isNil: false,
		},
		{
			name:  "Net ErrClosed error",
			err:   net.ErrClosed,
			isNil: false,
		},
		{
			name:  "Unexpected error",
			err:   errors.New("unexpected error"),
			isNil: false,
		},
		{
			name: "Nolmal Closure error",
			err: websocket.CloseError{
				Code:   websocket.StatusNormalClosure,
				Reason: "normal closure",
			},
			isNil: false,
		},
		{
			name: "Unexpected Close error",
			err: websocket.CloseError{
				Code:   websocket.StatusPolicyViolation,
				Reason: "unexpected close",
			},
			isNil: false,
		},
		{
			name:  "Nil error",
			err:   nil,
			isNil: true,
		},
		{
			name:  "Syscall EPIPE error",
			err:   syscall.EPIPE,
			isNil: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := handleError(tt.err)

			if tt.isNil {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestConnection_Connect_Success(t *testing.T) {
	s := httptest.NewServer(createEchoWSHandler())
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String(), &Options{})
	assert.NoError(t, err)

	expectedData := "test data"
	respRecieved := make(chan struct{})

	conn.SetOnMessage(func(_ context.Context, data []byte, _ bool) {
		assert.Equal(t, expectedData, string(data))
		close(respRecieved)
	})

	wg := &sync.WaitGroup{}
	wg.Add(1)

	defer func() {
		_ = conn.Close()

		wg.Wait()
	}()

	go func() {
		defer wg.Done()

		err := conn.Connect(context.Background())
		assert.ErrorIs(t, err, ErrConnectionClosed)
	}()

	select {
	case <-conn.Ready():
	case <-time.After(1 * time.Second):
		t.Fatal("timeout waiting for connection")
	}

	err = conn.Send(context.Background(), expectedData)
	assert.NoError(t, err)

	select {
	case <-respRecieved:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for response")
	}
}

func TestConnection_Connect_NoCallback(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	err = conn.Connect(context.Background())
	assert.Error(t, err)
}

func TestConnection_Connect_AlreadyConnected(t *testing.T) {
	s := httptest.NewServer(createEchoWSHandler())
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String(), &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	wg := &sync.WaitGroup{}
	wg.Add(1)

	defer func() {
		_ = conn.Close()

		wg.Wait()
	}()

	go func() {
		defer wg.Done()

		err = conn.Connect(context.Background())
		assert.ErrorIs(t, err, ErrConnectionClosed)
	}()

	select {
	case <-conn.Ready():
	case <-time.After(1 * time.Second):
	}

	err = conn.Connect(context.Background())
	assert.Error(t, err)
}

func TestConnection_Connect_ContextCancelled(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = conn.Connect(ctx)
	assert.NoError(t, err)
}

func TestConnection_Send_ContextCancelled(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = conn.Send(ctx, "test data")
	assert.Error(t, err)
}

func TestConnection_Close_NotConnected(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	err = conn.Close()
	assert.EqualError(t, err, "connection is not established")
}

func TestConnection_Ping_Success(t *testing.T) {
	s := httptest.NewServer(createEchoWSHandler())
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String(), &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	wg := &sync.WaitGroup{}
	wg.Add(1)

	defer func() {
		_ = conn.Close()

		wg.Wait()
	}()

	go func() {
		defer wg.Done()

		err = conn.Connect(context.Background())
		assert.ErrorIs(t, err, ErrConnectionClosed)
	}()

	select {
	case <-conn.Ready():
	case <-time.After(1 * time.Second):
		t.Fatal("timeout waiting for connection")
	}

	err = conn.Ping(context.Background())
	assert.NoError(t, err)
}

func TestConnection_Ping_ContextCancelled(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = conn.Ping(ctx)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestConnection_Ping_NotConnected(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err = conn.Ping(ctx)
	assert.Error(t, err)
}

func TestConnection_ConcurrentOperations(t *testing.T) {
	s := httptest.NewServer(createEchoWSHandler())
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String(), &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	connectDone := make(chan struct{})

	go func() {
		defer close(connectDone)

		_ = conn.Connect(context.Background())
	}()

	// Wait until the connection is ready before hammering it concurrently.
	select {
	case <-conn.Ready():
	case <-time.After(1 * time.Second):
		t.Fatal("timeout waiting for connection")
	}

	const goroutines = 10

	var wg sync.WaitGroup

	wg.Add(goroutines)

	for range goroutines {
		go func() {
			defer wg.Done()

			for range 20 {
				_ = conn.Send(context.Background(), "ping")
				_ = conn.Ping(context.Background())
			}
		}()
	}

	wg.Wait()

	_ = conn.Close()

	<-connectDone
}

func TestConnection_SendBinary_Success(t *testing.T) {
	received := make(chan []byte, 1)
	msgType := make(chan websocket.MessageType, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() {
			_ = c.Close(websocket.StatusNormalClosure, "")
		}()

		mt, reader, err := c.Reader(r.Context())
		if err != nil {
			return
		}

		data, err := io.ReadAll(reader)
		if err != nil {
			return
		}

		msgType <- mt

		received <- data
	}))
	defer server.Close()

	conn, err := New("ws://"+server.Listener.Addr().String(), &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	connectDone := make(chan struct{})

	go func() {
		defer close(connectDone)

		_ = conn.Connect(context.Background())
	}()

	select {
	case <-conn.Ready():
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for connection")
	}

	payload := []byte{0xDE, 0xAD, 0xBE, 0xEF}
	err = conn.SendBinary(context.Background(), payload)
	assert.NoError(t, err)

	select {
	case mt := <-msgType:
		assert.Equal(t, websocket.MessageBinary, mt)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for message type")
	}

	select {
	case data := <-received:
		assert.Equal(t, payload, data)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for received data")
	}
}

func TestConnection_SendBinary_ContextCancelled(t *testing.T) {
	conn, err := New("ws://localhost:0", &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = conn.SendBinary(ctx, []byte{0x01})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "context canceled while waiting to send")
}

func TestConnection_HandleMessage_Binary(t *testing.T) {
	payload := []byte{0x01, 0x02, 0x03}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() {
			_ = c.Close(websocket.StatusNormalClosure, "")
		}()

		if err := c.Write(r.Context(), websocket.MessageBinary, payload); err != nil {
			return
		}

		// Keep connection open until client closes.
		<-r.Context().Done()
	}))
	defer server.Close()

	receivedData := make(chan []byte, 1)
	receivedBinary := make(chan bool, 1)

	conn, err := New("ws://"+server.Listener.Addr().String(), &Options{})
	assert.NoError(t, err)

	conn.SetOnMessage(func(_ context.Context, data []byte, isBinary bool) {
		receivedData <- data

		receivedBinary <- isBinary
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	connectDone := make(chan struct{})

	go func() {
		defer close(connectDone)

		_ = conn.Connect(ctx)
	}()

	select {
	case data := <-receivedData:
		assert.Equal(t, payload, data)
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for binary message data")
	}

	select {
	case isBinary := <-receivedBinary:
		assert.True(t, isBinary, "expected isBinary=true for binary frame")
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for isBinary flag")
	}
}

func TestConnection_Connect_MaxMessageSize(t *testing.T) {
	tests := []struct {
		name        string
		maxSize     int64
		payloadSize int
		wantTooBig  bool
	}{
		{
			name:        "raised limit delivers message above default",
			maxSize:     2 * DefaultMaxMessageSize,
			payloadSize: DefaultMaxMessageSize + DefaultMaxMessageSize/2,
		},
		{
			name:        "raised limit rejects message above limit",
			maxSize:     2 * DefaultMaxMessageSize,
			payloadSize: 2*DefaultMaxMessageSize + 1,
			wantTooBig:  true,
		},
		{
			name:        "lowered limit delivers message at limit",
			maxSize:     1024,
			payloadSize: 1024,
		},
		{
			name:        "lowered limit rejects message above limit",
			maxSize:     1024,
			payloadSize: 2048,
			wantTooBig:  true,
		},
		{
			name:        "zero limit delivers message at default",
			maxSize:     0,
			payloadSize: DefaultMaxMessageSize,
		},
		{
			name:        "zero limit rejects message above default",
			maxSize:     0,
			payloadSize: DefaultMaxMessageSize + 1,
			wantTooBig:  true,
		},
		{
			name:        "negative limit delivers message at default",
			maxSize:     -1,
			payloadSize: DefaultMaxMessageSize,
		},
		{
			name:        "negative limit rejects message above default",
			maxSize:     -1,
			payloadSize: DefaultMaxMessageSize + 1,
			wantTooBig:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := make([]byte, tt.payloadSize)

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}

				defer func() {
					_ = c.Close(websocket.StatusNormalClosure, "")
				}()

				if err := c.Write(r.Context(), websocket.MessageBinary, payload); err != nil {
					return
				}

				// Keep reading so the close handshake is processed until the client goes away.
				for {
					if _, _, err := c.Read(r.Context()); err != nil {
						return
					}
				}
			}))
			defer server.Close()

			conn, err := New("ws://"+server.Listener.Addr().String(), &Options{MaxMessageSize: tt.maxSize})
			assert.NoError(t, err)

			received := make(chan int, 1)

			conn.SetOnMessage(func(_ context.Context, data []byte, _ bool) {
				received <- len(data)
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			connectErr := make(chan error, 1)

			go func() {
				connectErr <- conn.Connect(ctx)
			}()

			if tt.wantTooBig {
				select {
				case err := <-connectErr:
					assert.ErrorIs(t, err, websocket.ErrMessageTooBig)
					assert.ErrorContains(t, err, "read limited at")
				case size := <-received:
					t.Fatalf("message of %d bytes was delivered above the limit", size)
				case <-time.After(5 * time.Second):
					t.Fatal("timeout waiting for read-limit error")
				}

				return
			}

			select {
			case size := <-received:
				assert.Equal(t, tt.payloadSize, size)
			case err := <-connectErr:
				t.Fatalf("connection ended before the message was delivered: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for message")
			}

			assert.NoError(t, conn.Close())

			select {
			case err := <-connectErr:
				assert.ErrorIs(t, err, ErrConnectionClosed)
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for connection to stop")
			}
		})
	}
}

// outboundOp describes one of the three outbound operations of a Connection
// together with the error texts it is expected to produce.
type outboundOp struct {
	run           func(ctx context.Context, conn *Connection) error
	name          string
	waitErrPrefix string
	failErrPrefix string
}

// outboundOps lists Send, SendBinary and Ping with their user-visible error texts.
func outboundOps() []outboundOp {
	return []outboundOp{
		{
			name: "Send",
			run: func(ctx context.Context, conn *Connection) error {
				return conn.Send(ctx, "test data")
			},
			waitErrPrefix: "context canceled while waiting to send: ",
			failErrPrefix: "failed to write to WebSocket: ",
		},
		{
			name: "SendBinary",
			run: func(ctx context.Context, conn *Connection) error {
				return conn.SendBinary(ctx, []byte{0x01, 0x02})
			},
			waitErrPrefix: "context canceled while waiting to send: ",
			failErrPrefix: "failed to write to WebSocket: ",
		},
		{
			name: "Ping",
			run: func(ctx context.Context, conn *Connection) error {
				return conn.Ping(ctx)
			},
			waitErrPrefix: "context canceled while waiting to ping: ",
			failErrPrefix: "failed to send ping: ",
		},
	}
}

func TestConnection_Outbound_ContextEndsBeforeReady(t *testing.T) {
	contexts := []struct {
		newCtx  func() (context.Context, context.CancelFunc)
		wantErr error
		name    string
	}{
		{
			name: "canceled",
			newCtx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()

				return ctx, cancel
			},
			wantErr: context.Canceled,
		},
		{
			name: "deadline exceeded",
			newCtx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			wantErr: context.DeadlineExceeded,
		},
	}

	for _, op := range outboundOps() {
		for _, tt := range contexts {
			t.Run(op.name+"/"+tt.name, func(t *testing.T) {
				conn, err := New("ws://localhost:0", &Options{})
				assert.NoError(t, err)

				ctx, cancel := tt.newCtx()
				defer cancel()

				err = op.run(ctx, conn)
				assert.EqualError(t, err, op.waitErrPrefix+tt.wantErr.Error())
				assert.ErrorIs(t, err, tt.wantErr)
			})
		}
	}
}

func TestConnection_Outbound_ReadyWithoutSocket(t *testing.T) {
	for _, op := range outboundOps() {
		t.Run(op.name, func(t *testing.T) {
			conn, err := New("ws://localhost:0", &Options{})
			assert.NoError(t, err)

			// Mark the connection as ready without ever dialing, so there is no socket.
			close(conn.ready)

			err = op.run(context.Background(), conn)
			assert.EqualError(t, err, "connection not established")
		})
	}
}

func TestConnection_Outbound_ClosedConnection(t *testing.T) {
	for _, op := range outboundOps() {
		t.Run(op.name, func(t *testing.T) {
			s := httptest.NewServer(createEchoWSHandler())
			defer s.Close()

			conn, err := New("ws://"+s.Listener.Addr().String(), &Options{})
			assert.NoError(t, err)

			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			connectErr := make(chan error, 1)

			go func() {
				connectErr <- conn.Connect(context.Background())
			}()

			select {
			case <-conn.Ready():
			case <-time.After(1 * time.Second):
				t.Fatal("timeout waiting for connection")
			}

			// Close the connection normally and wait for the read loop to stop.
			assert.NoError(t, conn.Close())

			select {
			case err := <-connectErr:
				assert.ErrorIs(t, err, ErrConnectionClosed)
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for connection to close")
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			err = op.run(ctx, conn)
			assert.EqualError(t, err, op.failErrPrefix+"connection closed")
			assert.ErrorIs(t, err, ErrConnectionClosed)
		})
	}
}

func TestConnection_Outbound_ContextCancelledWhileRunning(t *testing.T) {
	payload := make([]byte, 32<<20)

	operations := map[string]func(ctx context.Context, conn *Connection) error{
		"Send":       func(ctx context.Context, conn *Connection) error { return conn.Send(ctx, string(payload)) },
		"SendBinary": func(ctx context.Context, conn *Connection) error { return conn.SendBinary(ctx, payload) },
		"Ping":       func(ctx context.Context, conn *Connection) error { return conn.Ping(ctx) },
	}

	for name, run := range operations {
		t.Run(name, func(t *testing.T) {
			testEnd := t.Context()

			// The server never reads, so the write fills the buffers and blocks, and the ping gets no pong.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}

				defer func() { _ = c.CloseNow() }()

				<-testEnd.Done()
			}))
			t.Cleanup(server.Close)

			conn, err := New("ws"+server.URL[len("http"):], &Options{})
			assert.NoError(t, err)

			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			go func() { _ = conn.Connect(testEnd) }()

			select {
			case <-conn.Ready():
			case <-time.After(5 * time.Second):
				t.Fatal("not connected")
			}

			ctx, cancel := context.WithCancel(testEnd)
			defer cancel()

			timer := time.AfterFunc(100*time.Millisecond, cancel)
			defer timer.Stop()

			assert.ErrorIs(t, run(ctx, conn), context.Canceled)
		})
	}
}

func TestConnection_CancelledWhileMessageIsHandled(t *testing.T) {
	// The server only sends, so it never answers a closing handshake.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() { _ = c.CloseNow() }()

		var writeErr error
		for writeErr == nil {
			writeErr = c.Write(r.Context(), websocket.MessageText, []byte("hello"))
		}
	}))
	defer server.Close()

	conn, err := New("ws"+strings.TrimPrefix(server.URL, "http"), &Options{})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	conn.SetOnMessage(func(context.Context, []byte, bool) { cancel() })

	require.NoError(t, conn.Connect(ctx))

	begun := time.Now()
	_ = conn.Close()

	assert.Less(t, time.Since(begun), 2*time.Second)
}
