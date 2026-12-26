package ws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const (
	DefaultMaxMessageSize = 1024 * 1024
)

// ErrConnectionClosed is returned when the connection is closed, whatever the reason.
var ErrConnectionClosed = errors.New("connection closed")

// ErrNormalClosure is returned when the peer closes the connection with a normal closure: status 1000, or a
// close frame that carries no status code (reported as status 1005).
// It wraps ErrConnectionClosed, so errors.Is matches both.
var ErrNormalClosure = fmt.Errorf("%w: normal closure", ErrConnectionClosed)

// errInvalidHeader does not quote the header: any part of a malformed one can hold a secret.
var errInvalidHeader = errors.New(`invalid header: it must look like "Name: value"`)

// errMultilineHeader does not quote the header either, for the same reason.
var errMultilineHeader = errors.New("invalid header: it must not contain a line break")

type reader interface {
	Read(p []byte) (n int, err error)
}

type Connection struct {
	output    io.Writer
	url       *url.URL
	ws        *websocket.Conn
	onMessage func(context.Context, []byte, bool)
	opts      *websocket.DialOptions
	ready     chan struct{}
	msgSize   int64
	l         sync.Mutex
}

type Options struct {
	Output io.Writer
	// Warnings is where warnings go that do not stop the connection. They are dropped if it is nil.
	Warnings            io.Writer
	UserAgent           string
	Headers             []string
	MaxMessageSize      int64
	Timeout             time.Duration
	SkipSSLVerification bool
}

// New initializes a new WebSocket connection configuration with specified URL and options.
// It takes wsURL, a string representing the WebSocket URL, and opts, a pointer to Options with custom settings.
// It returns a pointer to a Connection and possible error if the URL is empty, poorly formatted, has no host or
// a scheme other than ws, wss, http and https, or if headers are invalid. An empty header is ignored. The error never quotes the URL or a header, which can hold secrets.
func New(wsURL string, opts *Options) (*Connection, error) {
	if wsURL == "" {
		return nil, errors.New("url is empty")
	}

	if opts == nil {
		opts = &Options{}
	}

	parsedURL, err := url.Parse(wsURL)
	if err != nil || !isWebSocketURL(parsedURL) {
		return nil, errInvalidURL
	}

	httpCli := &http.Client{
		Transport:     newRequestLogger(opts.Output, opts.SkipSSLVerification),
		CheckRedirect: newRedirectCheck(opts.Warnings),
		Timeout:       opts.Timeout,
	}

	headers := make(http.Header)

	for _, headerInput := range opts.Headers {
		// Scripts can pass an optional header that is empty.
		if headerInput == "" {
			continue
		}

		// Checked before the spaces are trimmed, which would hide a line break at either end.
		if strings.ContainsAny(headerInput, "\r\n") {
			return nil, errMultilineHeader
		}

		header, value, found := strings.Cut(headerInput, ":")
		header = strings.TrimSpace(header)

		// The HTTP client rejects an invalid name too, but its error quotes the name. When the colon after the name
		// is missing, that is everything up to a colon in the credentials.
		if !found || !isHeaderName(header) {
			return nil, errInvalidHeader
		}

		headers.Add(header, strings.TrimSpace(value))
	}

	if opts.UserAgent != "" && headers.Get("User-Agent") == "" {
		headers.Set("User-Agent", opts.UserAgent)
	}

	wsOpts := &websocket.DialOptions{
		HTTPClient: httpCli,
		HTTPHeader: headers,
	}

	var msgSize int64 = DefaultMaxMessageSize
	if opts.MaxMessageSize > 0 {
		msgSize = opts.MaxMessageSize
	}

	return &Connection{
		url:     parsedURL,
		opts:    wsOpts,
		ready:   make(chan struct{}),
		msgSize: msgSize,
		output:  opts.Output,
	}, nil
}

// isHeaderName reports whether name can be the name of an HTTP header: a token of RFC 9110, which is not empty and
// has only ASCII letters, digits and some punctuation.
func isHeaderName(name string) bool {
	const symbols = "!#$%&'*+-.^_`|~"

	for _, r := range name {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'

		if !isLetter && !isDigit && !strings.ContainsRune(symbols, r) {
			return false
		}
	}

	return name != ""
}

// SetOnMessage sets the callback function to handle incoming messages on the connection.
// It takes onMessage, a function with parameters context.Context, a byte slice [] and bool flag as input.
// The method does not return any value and is thread-safe, locking access to the callback function.
func (c *Connection) SetOnMessage(onMessage func(context.Context, []byte, bool)) {
	c.l.Lock()
	defer c.l.Unlock()

	c.onMessage = onMessage
}

// Connect establishes a WebSocket connection using the specified context.
// It returns an error if the onMessage callback is not set, the connection attempt fails,
// or if a connection is already established.
// It follows at most 9 redirects, and a server that the handshake is redirected to does not learn the URL that redirected to it.
// After a redirect to another host or port, or from wss to ws, the headers of the user are no longer sent, except Referer,
// User-Agent and Origin. A redirect from ws to wss on the default ports of the same host keeps them.
// The error of a failed attempt shows a URL only without credentials, query string and fragment, because these can hold secrets.
// A path that contains an @ is shown as *** up to its last @, because it can hold credentials too.
// If the query string or the fragment contains an @, the whole path is shown as ***, for the same reason.
// The same holds if the query string or the fragment of an earlier address in a chain of redirects contains an @.
// The scheme is shown as ws or wss if the URL given to New has one of these, also after a redirect, and as http or https otherwise.
// The method locks the connection during setup to ensure thread safety and sets the configured read limit on the WebSocket.
func (c *Connection) Connect(ctx context.Context) error {
	if c.onMessage == nil {
		return fmt.Errorf("onMessage callback is not set")
	}

	// The client and the options are copied, so that concurrent calls do not share the recorder.
	httpCli := *c.opts.HTTPClient
	recorder := &urlRecorder{next: httpCli.Transport}
	httpCli.Transport = recorder

	opts := *c.opts
	opts.HTTPClient = &httpCli

	startTime := time.Now()
	ws, resp, err := websocket.Dial(ctx, c.url.String(), &opts)

	if c.output != nil {
		handshakeDuration := time.Since(startTime)

		fmt.Fprintf(c.output, "WebSocket handshake completed in %v\n", handshakeDuration)
	}

	if err != nil {
		err = handleError(redactURLError(err, c.url.Scheme, recorder.urls))
		if err != nil {
			return fmt.Errorf("failed to dial WebSocket: %w", err)
		}

		return nil
	}

	if resp.Body != nil {
		_ = resp.Body.Close()
	}

	c.l.Lock()

	if c.ws != nil {
		c.l.Unlock()
		return fmt.Errorf("connection already established")
	}

	c.ws = ws
	close(c.ready)

	c.l.Unlock()

	ws.SetReadLimit(c.msgSize)

	return c.handleResponses(ctx, ws)
}

// Hostname retrieves the host name part of the URL stored in the Connection struct.
// It returns a string representing the host name.
func (c *Connection) Hostname() string {
	return c.url.Hostname()
}

// handleResponses manages incoming messages on a WebSocket connection until the context is canceled.
// It takes a context (ctx) for cancellation control and a websocket connection (ws) for message communication.
// It returns an error if there is an issue reading from the WebSocket or if handling a message fails.
// The function terminates without error if the context is canceled.
func (c *Connection) handleResponses(ctx context.Context, ws *websocket.Conn) error {
	for ctx.Err() == nil {
		msgType, reader, err := ws.Reader(ctx)
		if err != nil {
			err = handleError(err)
			if err != nil {
				return fmt.Errorf("failed to read from WebSocket: %w", err)
			}

			return nil
		}

		if err := c.handleMessage(ctx, msgType, reader); err != nil {
			err = handleError(err)
			if err != nil {
				return fmt.Errorf("failed to handle message: %w", err)
			}

			return nil
		}
	}

	// Reading with a cancelled context closes the connection at once. The same is done here, where ctx was cancelled
	// between two reads: Close would wait seconds for the answer of a server that only sends.
	_ = ws.CloseNow()

	return nil
}

// handleMessage processes an incoming WebSocket message for the Connection.
// It takes ctx of type context.Context, msgType of type websocket.MessageType, and msgReader of type reader.
// It returns an error if reading from the reader fails.
// The function reads all data from msgReader and invokes the onMessage callback with the read data and a binary flag.
func (c *Connection) handleMessage(ctx context.Context, msgType websocket.MessageType, msgReader reader) error {
	isBinary := msgType == websocket.MessageBinary

	data, err := io.ReadAll(msgReader)
	if err != nil {
		return fmt.Errorf("fail to read message: %w", err)
	}

	c.onMessage(ctx, data, isBinary)

	return nil
}

// handleError processes an error arising from a WebSocket connection.
// It takes an err parameter of type error and returns an error value.
// The method returns nil if the error is nil or context.Canceled.
// It returns ErrConnectionClosed if the error is io.EOF, net.ErrClosed or syscall.EPIPE, and ErrNormalClosure,
// which wraps ErrConnectionClosed, if it is a websocket.CloseError with websocket.StatusNormalClosure or
// websocket.StatusNoStatusRcvd (a close frame without a status code).
// It returns a formatted error message if the error is a websocket.CloseError with any other close code.
func handleError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return nil
	}

	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.EPIPE) {
		return ErrConnectionClosed
	}

	var ce websocket.CloseError
	if errors.As(err, &ce) {
		if ce.Code == websocket.StatusNormalClosure || ce.Code == websocket.StatusNoStatusRcvd {
			return ErrNormalClosure
		}

		return fmt.Errorf("connection closed: %s %s", ce.Code, ce.Reason)
	}

	return fmt.Errorf("connection error: %w", err)
}

// frame names the kind of outbound operation that transmit performs.
type frame int

const (
	textFrame   frame = iota // ws.Write(ctx, websocket.MessageText, payload)
	binaryFrame              // ws.Write(ctx, websocket.MessageBinary, payload)
	pingFrame                // ws.Ping(ctx); payload ignored; returns after the pong
)

// waitAction returns the verb used in the error reported when the context is done
// before the connection is ready.
func (f frame) waitAction() string {
	if f == pingFrame {
		return "ping"
	}

	return "send"
}

// failureLabel returns the prefix of the error reported when the operation fails.
func (f frame) failureLabel() string {
	if f == pingFrame {
		return "failed to send ping"
	}

	return "failed to write to WebSocket"
}

// transmit is the only path from an outbound operation to the live connection.
// It blocks until the connection is ready or ctx is done, reads the connection once
// under the mutex, releases the lock and then runs the operation named by kind with
// the caller's ctx. The payload is ignored for pingFrame.
// It returns an error if ctx is done before the connection is ready, if there is no
// connection, or if the operation fails. A failure caused by a canceled context wraps
// context.Canceled, so a caller never takes it for a completed operation.
// ErrConnectionClosed stays detectable with errors.Is.
// It is safe for concurrent use with Connect, Close and other transmit calls.
func (c *Connection) transmit(ctx context.Context, kind frame, payload []byte) error {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return fmt.Errorf("context canceled while waiting to %s: %w", kind.waitAction(), ctx.Err())
	}

	c.l.Lock()
	ws := c.ws
	c.l.Unlock()

	if ws == nil {
		return fmt.Errorf("connection not established")
	}

	var err error

	switch kind {
	case textFrame:
		err = ws.Write(ctx, websocket.MessageText, payload)
	case binaryFrame:
		err = ws.Write(ctx, websocket.MessageBinary, payload)
	case pingFrame:
		err = ws.Ping(ctx)
	default:
		return fmt.Errorf("unsupported frame kind: %d", kind)
	}

	// handleError drops this error, because a canceled context is the normal end of the read loop.
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", kind.failureLabel(), err)
	}

	if err = handleError(err); err != nil {
		return fmt.Errorf("%s: %w", kind.failureLabel(), err)
	}

	return nil
}

// Send transmits a message over an established WebSocket connection within a given context.
// It takes ctx of type context.Context and msg of type string as parameters.
// It returns an error if the context is canceled or if there is a failure writing to the WebSocket.
// The function waits for the connection to be ready before sending the message.
func (c *Connection) Send(ctx context.Context, msg string) error {
	return c.transmit(ctx, textFrame, []byte(msg))
}

// SendBinary transmits binary data over an established WebSocket connection within a given context.
// It takes ctx of type context.Context and data of type []byte as parameters.
// It returns an error if the context is canceled or if there is a failure writing to the WebSocket.
func (c *Connection) SendBinary(ctx context.Context, data []byte) error {
	return c.transmit(ctx, binaryFrame, data)
}

// Ping sends a ping frame to the WebSocket server to check the connection's liveness.
// It takes ctx of type context.Context as a parameter.
// It returns an error if the context is canceled or if there is a failure sending the ping
func (c *Connection) Ping(ctx context.Context) error {
	return c.transmit(ctx, pingFrame, nil)
}

// Close shuts down an established WebSocket connection gracefully.
// It returns an error if the connection is not yet established.
// The function ensures a normal closure status is sent to the WebSocket server.
func (c *Connection) Close() error {
	c.l.Lock()
	ws := c.ws
	c.l.Unlock()

	if ws == nil {
		return fmt.Errorf("connection is not established")
	}

	return ws.Close(websocket.StatusNormalClosure, "closing connection")
}

// Ready returns a channel that is closed when the WebSocket connection is established.
func (c *Connection) Ready() <-chan struct{} {
	return c.ready
}
