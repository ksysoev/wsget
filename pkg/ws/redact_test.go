package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew_KeepsURLSecretsOutOfErrors(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "invalid host", url: "ws://SECRET@[::1/?token=SECRET"},
		{name: "unescaped slash in the password", url: "ws://user:SECRET/SECRET@127.0.0.1:1/"},
		{name: "control character", url: "ws://127.0.0.1:1/?token=SECRET\n"},
		{name: "token as scheme", url: "SECRET:SECRET@127.0.0.1:1/"},
		{name: "no scheme", url: "127.0.0.1/?token=SECRET"},
		{name: "no slashes after the scheme", url: "ws:SECRET@127.0.0.1:1/"},
		{name: "no host", url: "ws:///SECRET@127.0.0.1:1/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.url, nil)

			assert.Equal(t, errInvalidURL, err)
		})
	}
}

func TestConnection_Connect_KeepsURLSecretsOutOfErrors(t *testing.T) {
	// Nothing listens on this address, so it refuses connections.
	const refused = "127.0.0.1:1"

	redirectTo := func(location string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(s.Close)

		return "ws" + strings.TrimPrefix(s.URL, "http") + "/?token=SECRET"
	}

	tests := []struct {
		cause    error
		name     string
		url      string
		expected string
	}{
		{
			name:     "refused connection",
			url:      "ws://SECRET:SECRET@" + refused + "/feed?token=SECRET#SECRET",
			expected: `Get "http://` + refused + `/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "encoded space in the user name",
			url:      "ws://SECRET%20SECRET:SECRET@" + refused + "/feed",
			expected: `Get "http://` + refused + `/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "encoded slash in the user name",
			url:      "ws://SECRET%2FSECRET:SECRET@" + refused + "/feed",
			expected: `Get "http://` + refused + `/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to an address that refuses connections",
			url:      redirectTo("wss://SECRET@" + refused + "/other?signature=SECRET"),
			expected: `Get "https://` + refused + `/other": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "password in the path",
			url:      "ws://" + refused + "/en:SECRET@example.com/feed",
			expected: `Get "http://` + refused + `/***@example.com/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to an address with a password in the path",
			url:      redirectTo("ws://" + refused + "/en:SECRET@example.com/feed"),
			expected: `Get "http://` + refused + `/***@example.com/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to a malformed address",
			url:      redirectTo("ws://" + refused + "/%zz?token=SECRET"),
			expected: errInvalidRedirect.Error(),
			cause:    errInvalidRedirect,
		},
		{
			name:     "redirect to a token as scheme",
			url:      redirectTo("SECRET:x@" + refused + "/"),
			expected: errInvalidRedirect.Error(),
			cause:    errInvalidRedirect,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New(tt.url, nil)
			require.NoError(t, err)

			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			err = conn.Connect(context.Background())
			require.ErrorContains(t, err, tt.expected)
			assert.NotContains(t, strings.ToUpper(err.Error()), "SECRET")
			assert.ErrorIs(t, err, tt.cause)
		})
	}
}

func TestShownURL(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		expected string
	}{
		{name: "no path", url: "http://example.com", expected: "http://example.com"},
		{name: "no @ in the path", url: "https://SECRET@example.com:8080/a//b?t=SECRET@x#SECRET@x", expected: "https://example.com:8080/a//b"},
		{name: "escaped path", url: "http://example.com/a%2Fb/my%20file", expected: "http://example.com/a%2Fb/my%20file"},
		{name: "password in the path", url: "http://tok.invalid/en:SECRET@example.com/feed", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "token without a password", url: "http://tok.invalid/SECRET@example.com/feed", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "several slashes", url: "http://tok.invalid//SECRET/SECRET@example.com", expected: "http://tok.invalid/***@example.com"},
		{name: "several @", url: "http://tok.invalid/SECRET@SECRET@example.com/feed", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "host and port before the slash", url: "http://alice:123/SECRET@example.com/feed", expected: "http://alice:123/***@example.com/feed"},
		{name: "escaped characters around the @", url: "http://tok.invalid/SECRET%2FSECRET@example.com/a%2Fb", expected: "http://tok.invalid/***@example.com/a%2Fb"},
		{name: "percent-encoded @", url: "http://example.com/pkg%401.0/feed", expected: "http://example.com/pkg%401.0/feed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(tt.url)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, shownURL(u))
		})
	}
}

func TestConnection_Connect_AcceptsAtSignInPath(t *testing.T) {
	paths := make(chan string, 1)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path

		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	}))
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String()+"/pkg@1.0/feed", nil)
	require.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	assert.ErrorIs(t, conn.Connect(context.Background()), ErrNormalClosure)
	assert.Equal(t, "/pkg@1.0/feed", <-paths)
}

func TestConnection_Connect_SendsURLSecretsToServer(t *testing.T) {
	requests := make(chan string, 1)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		requests <- user + ":" + password + " " + r.URL.String()

		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	}))
	defer s.Close()

	conn, err := New("ws://alice:PASSWORD@"+s.Listener.Addr().String()+"/feed?token=SECRET", nil)
	require.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	assert.ErrorIs(t, conn.Connect(context.Background()), ErrNormalClosure)
	assert.Equal(t, "alice:PASSWORD /feed?token=SECRET", <-requests)
}
