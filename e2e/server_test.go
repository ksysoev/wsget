//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
)

// message is a WebSocket message received or sent by a server.
type message struct {
	data string
	kind websocket.MessageType
}

// behaviour is what a server does with one client connection. The connection is closed when it returns.
// It must return when a read or a write on c fails, which also happens at the end of the test.
type behaviour func(ctx context.Context, s *server, c *websocket.Conn)

// server is a local WebSocket server that records the messages it receives.
type server struct {
	handshake http.Header
	url       string
	received  []message
	mu        sync.Mutex
	// ignorePings makes the server leave the pings of its clients unanswered.
	ignorePings atomic.Bool
	// ponged tells that a client answered a ping of the server, sent by pushDuringPing.
	ponged atomic.Bool
}

// startServer starts a WebSocket server on localhost that serves every connection with serve.
// The server stops when the test ends, after all its connections are done.
func startServer(t *testing.T, serve behaviour) *server {
	t.Helper()

	return start(t, serve, httptest.NewServer)
}

// startTLSServer is startServer for wss: the server has a self-signed certificate.
func startTLSServer(t *testing.T, serve behaviour) *server {
	t.Helper()

	return start(t, serve, httptest.NewTLSServer)
}

// startHangingServer starts a server that gets the handshake request and never answers it.
// The server stops when the test ends.
func startHangingServer(t *testing.T) *server {
	t.Helper()

	ctx := t.Context()
	s := &server{}

	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		s.recordHandshake(r.Header)

		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	t.Cleanup(srv.Close)

	s.url = webSocketURL(srv)

	return s
}

// webSocketURL returns the ws or wss URL of an HTTP server.
func webSocketURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// start serves every WebSocket connection with serve, on the HTTP server that listen creates.
func start(t *testing.T, serve behaviour, listen func(http.Handler) *httptest.Server) *server {
	t.Helper()

	// The context of the test is cancelled just before its cleanups run, which ends the connections.
	ctx := t.Context()
	s := &server{}

	// httptest.Server.Close does not wait for the handlers of WebSocket connections.
	var handlers sync.WaitGroup

	srv := listen(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()

		s.recordHandshake(r.Header)

		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OnPingReceived: func(context.Context, []byte) bool { return !s.ignorePings.Load() },
		})
		if err != nil {
			t.Errorf("server failed to accept a WebSocket connection: %v", err)

			return
		}

		defer func() { _ = c.CloseNow() }()

		serve(ctx, s, c)
	}))

	t.Cleanup(func() {
		srv.Close()
		handlers.Wait()
	})

	s.url = webSocketURL(srv)

	return s
}

// recordHandshake keeps the headers of the latest handshake request.
func (s *server) recordHandshake(h http.Header) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.handshake = h.Clone()
}

// headers returns the headers of the latest handshake request, or nil if there was none.
func (s *server) headers() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.handshake
}

// read waits for the next message on c and records it.
// It returns an error if the connection ends first.
func (s *server) read(ctx context.Context, c *websocket.Conn) (message, error) {
	kind, data, err := c.Read(ctx)
	if err != nil {
		return message{}, err
	}

	msg := message{kind: kind, data: string(data)}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.received = append(s.received, msg)

	return msg, nil
}

// messages returns the messages received so far on all connections, in the order they were read.
func (s *server) messages() []message {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]message(nil), s.received...)
}

// text returns a text message with data.
func text(data string) message {
	return message{kind: websocket.MessageText, data: data}
}

// binary returns a binary message with data.
func binary(data string) message {
	return message{kind: websocket.MessageBinary, data: data}
}

// echo is the behaviour of a server that sends every message back until the client disconnects.
func echo(ctx context.Context, s *server, c *websocket.Conn) {
	for {
		msg, err := s.read(ctx, c)
		if err != nil {
			return
		}

		if err := c.Write(ctx, msg.kind, []byte(msg.data)); err != nil {
			return
		}
	}
}

// greet returns the behaviour of a server that sends greeting right after the handshake and then echoes.
func greet(greeting string) behaviour {
	return func(ctx context.Context, s *server, c *websocket.Conn) {
		if err := c.Write(ctx, websocket.MessageText, []byte(greeting)); err != nil {
			return
		}

		echo(ctx, s, c)
	}
}

// silent is the behaviour of a server that reads every message and never sends one.
func silent(ctx context.Context, s *server, c *websocket.Conn) {
	for {
		if _, err := s.read(ctx, c); err != nil {
			return
		}
	}
}

// push returns the behaviour of a server that sends msgs and closes the connection normally.
func push(msgs ...message) behaviour {
	return func(ctx context.Context, s *server, c *websocket.Conn) {
		for _, msg := range msgs {
			if err := c.Write(ctx, msg.kind, []byte(msg.data)); err != nil {
				return
			}
		}

		closeWith(websocket.StatusNormalClosure)(ctx, s, c)
	}
}

// pushDuringPing returns the behaviour of a server that waits for one message, sends msgs and never answers a ping.
// It sets s.ponged once the client has taken all of msgs: a client handles what it receives in order, so its
// answer to a ping sent after msgs tells that it has.
func pushDuringPing(msgs ...message) behaviour {
	return afterRequest(func(ctx context.Context, s *server, c *websocket.Conn) {
		s.ignorePings.Store(true)

		for _, msg := range msgs {
			if err := c.Write(ctx, msg.kind, []byte(msg.data)); err != nil {
				return
			}
		}

		go func() {
			if err := c.Ping(ctx); err == nil {
				s.ponged.Store(true)
			}
		}()

		// Reading is what receives the pong.
		silent(ctx, s, c)
	})
}

// closeWith returns the behaviour of a server that closes the connection with code at once.
// With websocket.StatusNoStatusRcvd the close frame carries no status.
func closeWith(code websocket.StatusCode) behaviour {
	return closeWithReason(code, "")
}

// closeWithReason returns the behaviour of a server that closes the connection with code and reason at once.
func closeWithReason(code websocket.StatusCode, reason string) behaviour {
	return func(_ context.Context, _ *server, c *websocket.Conn) {
		_ = c.Close(code, reason)
	}
}

// drop is the behaviour of a server that ends the connection without a close frame.
func drop(_ context.Context, _ *server, c *websocket.Conn) {
	_ = c.CloseNow()
}

// afterRequest returns the behaviour of a server that waits for one message and then behaves like next.
func afterRequest(next behaviour) behaviour {
	return func(ctx context.Context, s *server, c *websocket.Conn) {
		if _, err := s.read(ctx, c); err != nil {
			return
		}

		next(ctx, s, c)
	}
}
