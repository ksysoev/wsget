//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

// message is a WebSocket message received by a server.
type message struct {
	data string
	kind websocket.MessageType
}

// behaviour is what a server does with one client connection. The connection is closed when it returns.
// It must return when a read or a write on c fails, which also happens at the end of the test.
type behaviour func(ctx context.Context, s *server, c *websocket.Conn)

// server is a local WebSocket server that records the messages it receives.
type server struct {
	url      string
	received []message
	mu       sync.Mutex
}

// startServer starts a WebSocket server on localhost that serves every connection with serve.
// The server stops when the test ends, after all its connections are done.
func startServer(t *testing.T, serve behaviour) *server {
	t.Helper()

	// The context of the test is cancelled just before its cleanups run, which ends the connections.
	ctx := t.Context()
	s := &server{}

	// httptest.Server.Close does not wait for the handlers of WebSocket connections.
	var handlers sync.WaitGroup

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()

		c, err := websocket.Accept(w, r, nil)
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

	s.url = "ws" + strings.TrimPrefix(srv.URL, "http")

	return s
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
