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
			expected: `Get "ws://` + refused + `/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "encoded space in the user name",
			url:      "ws://SECRET%20SECRET:SECRET@" + refused + "/feed",
			expected: `Get "ws://` + refused + `/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "encoded slash in the user name",
			url:      "ws://SECRET%2FSECRET:SECRET@" + refused + "/feed",
			expected: `Get "ws://` + refused + `/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to an address that refuses connections",
			url:      redirectTo("wss://SECRET@" + refused + "/other?signature=SECRET"),
			expected: `Get "wss://` + refused + `/other": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "password in the path",
			url:      "ws://" + refused + "/en:SECRET@example.com/feed",
			expected: `Get "ws://` + refused + `/***@example.com/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to an address with a password in the path",
			url:      redirectTo("ws://" + refused + "/en:SECRET@example.com/feed"),
			expected: `Get "ws://` + refused + `/***@example.com/feed": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "password with a slash and a ?",
			url:      "ws://" + refused + "/en:SECRET?SECRET@example.com/feed",
			expected: `Get "ws://` + refused + `/***": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to an address with a password with a slash and a ?",
			url:      redirectTo("ws://" + refused + "/en:SECRET?SECRET@example.com/feed"),
			expected: `Get "ws://` + refused + `/***": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "password with a slash and a #",
			url:      "ws://" + refused + "/en:SECRET#SECRET@example.com/feed",
			expected: `Get "ws://` + refused + `/***": dial tcp ` + refused,
			cause:    syscall.ECONNREFUSED,
		},
		{
			name:     "redirect to an address with a password with a slash and a #",
			url:      redirectTo("ws://" + refused + "/en:SECRET#SECRET@example.com/feed"),
			expected: `Get "ws://` + refused + `/***": dial tcp ` + refused,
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

func TestConnection_Connect_ShowsTypedSchemeInErrors(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		redirect string
		expected string
	}{
		{name: "ws", url: "ws://example.com/feed", expected: "ws://example.com/feed"},
		{name: "wss", url: "wss://example.com/feed", expected: "wss://example.com/feed"},
		{name: "http", url: "http://example.com/feed", expected: "http://example.com/feed"},
		{name: "https", url: "https://example.com/feed", expected: "https://example.com/feed"},
		{name: "upper case", url: "WSS://example.com/feed", expected: "wss://example.com/feed"},
		{name: "ws to https", url: "ws://example.com/", redirect: "https://example.org/b", expected: "wss://example.org/b"},
		{name: "wss to http", url: "wss://example.com/", redirect: "http://example.org/b", expected: "ws://example.org/b"},
		{name: "wss to a relative address", url: "wss://example.com/", redirect: "/b", expected: "wss://example.com/b"},
		{name: "http to wss", url: "http://example.com/", redirect: "wss://example.org/b", expected: "https://example.org/b"},
		{name: "https to ws", url: "https://example.com/", redirect: "ws://example.org/b", expected: "http://example.org/b"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New(tt.url, nil)
			require.NoError(t, err)

			redirect := tt.redirect

			// The addresses do not exist: this answers in place of their servers.
			conn.opts.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if redirect == "" {
					return nil, syscall.ECONNREFUSED
				}

				header := http.Header{"Location": {redirect}}
				redirect = ""

				return &http.Response{StatusCode: http.StatusFound, Header: header, Body: http.NoBody, Request: req}, nil
			})
			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			err = conn.Connect(context.Background())
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
			assert.ErrorContains(t, err, `Get "`+tt.expected+`": `+syscall.ECONNREFUSED.Error())
		})
	}
}

func TestConnection_Connect_HidesPathAfterRedirect(t *testing.T) {
	tests := []struct {
		name     string
		expected string
		// urls are the addresses of the chain: each but the last redirects to the next one, and the last one fails.
		urls []string
	}{
		{
			name: "fragment dropped",
			urls: []string{
				"ws://example.com/en:SECRET#SECRET@example.org/feed",
				"wss://example.com/en:SECRET",
			},
			expected: "wss://example.com/***",
		},
		{
			name: "query string dropped",
			urls: []string{
				"ws://example.com/en:SECRET?SECRET@example.org/feed",
				"wss://example.com/en:SECRET",
			},
			expected: "wss://example.com/***",
		},
		{
			name: "relative address",
			urls: []string{
				"ws://example.com/en:SECRET#SECRET@example.org/feed",
				"/en:SECRET/",
			},
			expected: "ws://example.com/***",
		},
		{
			name: "@ only in the first of several",
			urls: []string{
				"ws://example.com/en:SECRET#SECRET@example.org/feed",
				"ws://example.com/a",
				"ws://example.net/b",
			},
			expected: "ws://example.net/***",
		},
		{
			name: "@ only in the middle",
			urls: []string{
				"ws://example.com/a",
				"ws://example.com/en:SECRET?SECRET@example.org/feed",
				"ws://example.net/SECRET",
			},
			expected: "ws://example.net/***",
		},
		{
			name: "@ in the path of the last address too",
			urls: []string{
				"ws://example.com/en:SECRET?SECRET@example.org/feed",
				"ws://example.com/en:SECRET@SECRET",
			},
			expected: "ws://example.com/***",
		},
		{
			name: "no @",
			urls: []string{
				"ws://example.com/a?t=SECRET#SECRET",
				"ws://example.com/b",
			},
			expected: "ws://example.com/b",
		},
		{
			name: "percent-encoded @",
			urls: []string{
				"ws://example.com/a?t=SECRET%40x#SECRET%40x",
				"ws://example.com/b",
			},
			expected: "ws://example.com/b",
		},
		{
			name: "@ only in the path of the last address",
			urls: []string{
				"ws://example.com/a",
				"ws://example.com/SECRET@example.org/feed",
			},
			expected: "ws://example.com/***@example.org/feed",
		},
		{
			name: "@ only in the path of the first address",
			urls: []string{
				"ws://example.com/pkg@1.0/feed",
				"ws://example.com/b",
			},
			expected: "ws://example.com/b",
		},
		{
			name: "empty path",
			urls: []string{
				"ws://example.com/a?t=SECRET@x",
				"ws://example.net",
			},
			expected: "ws://example.net",
		},
		{
			name: "only a slash",
			urls: []string{
				"ws://example.com/a#SECRET@x",
				"ws://example.net/",
			},
			expected: "ws://example.net/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := New(tt.urls[0], nil)
			require.NoError(t, err)

			requests := 0

			// The addresses do not exist: this answers in place of their servers.
			conn.opts.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++

				if requests == len(tt.urls) {
					return nil, syscall.ECONNREFUSED
				}

				header := http.Header{"Location": {tt.urls[requests]}}

				return &http.Response{StatusCode: http.StatusFound, Header: header, Body: http.NoBody, Request: req}, nil
			})
			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			err = conn.Connect(context.Background())
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
			assert.ErrorContains(t, err, `Get "`+tt.expected+`": `+syscall.ECONNREFUSED.Error())
			assert.NotContains(t, err.Error(), "SECRET")
			assert.Equal(t, len(tt.urls), requests)
		})
	}
}

func TestConnection_Connect_AcceptsAtSignThroughRedirect(t *testing.T) {
	urls := make(chan string, 2)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		urls <- r.URL.String()

		if r.URL.Path == "/first" {
			http.Redirect(w, r, "/last?email=c@d.com", http.StatusFound)

			return
		}

		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	}))
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String()+"/first?email=a@b.com#a@b.com", nil)
	require.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	require.ErrorIs(t, conn.Connect(context.Background()), ErrNormalClosure)
	require.Len(t, urls, 2)
	assert.Equal(t, "/first?email=a@b.com", <-urls)
	assert.Equal(t, "/last?email=c@d.com", <-urls)
}

func TestShownURL(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		expected string
	}{
		{name: "no path", url: "http://example.com", expected: "http://example.com"},
		{name: "no @ after the host", url: "https://SECRET@example.com:8080/a//b?t=SECRET#SECRET", expected: "https://example.com:8080/a//b"},
		{name: "escaped path", url: "http://example.com/a%2Fb/my%20file", expected: "http://example.com/a%2Fb/my%20file"},
		{name: "password in the path", url: "http://tok.invalid/en:SECRET@example.com/feed", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "token without a password", url: "http://tok.invalid/SECRET@example.com/feed", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "several slashes", url: "http://tok.invalid//SECRET/SECRET@example.com", expected: "http://tok.invalid/***@example.com"},
		{name: "several @", url: "http://tok.invalid/SECRET@SECRET@example.com/feed", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "host and port before the slash", url: "http://alice:123/SECRET@example.com/feed", expected: "http://alice:123/***@example.com/feed"},
		{name: "escaped characters around the @", url: "http://tok.invalid/SECRET%2FSECRET@example.com/a%2Fb", expected: "http://tok.invalid/***@example.com/a%2Fb"},
		{name: "percent-encoded @", url: "http://example.com/pkg%401.0/feed", expected: "http://example.com/pkg%401.0/feed"},
		{name: "password with a slash and a ?", url: "http://tok.invalid/en:SECRET?SECRET@example.com/feed", expected: "http://tok.invalid/***"},
		{name: "password with a slash and a #", url: "http://tok.invalid/en:SECRET#SECRET@example.com/feed", expected: "http://tok.invalid/***"},
		{name: "password with a slash, a ? and a #", url: "http://tok.invalid/en:SECRET?SECRET#SECRET@example.com/feed", expected: "http://tok.invalid/***"},
		{name: "token with a slash and a ?", url: "http://tok.invalid/SECRET?SECRET@example.com", expected: "http://tok.invalid/***"},
		{name: "token with a slash and a #", url: "http://tok.invalid/SECRET#SECRET@example.com", expected: "http://tok.invalid/***"},
		{name: "@ in the path and the query string", url: "http://tok.invalid/SECRET@SECRET?SECRET@example.com", expected: "http://tok.invalid/***"},
		{name: "@ in the path and the fragment", url: "http://tok.invalid/SECRET@SECRET#SECRET@example.com", expected: "http://tok.invalid/***"},
		{name: "@ only in the path", url: "http://tok.invalid/SECRET@example.com/feed?t=SECRET#SECRET", expected: "http://tok.invalid/***@example.com/feed"},
		{name: "percent-encoded @ after the path", url: "http://example.com/feed?t=SECRET%40x#SECRET%40x", expected: "http://example.com/feed"},
		{name: "no path and an @ in the query string", url: "http://example.com?t=SECRET@x", expected: "http://example.com"},
		{name: "only a slash and an @ in the fragment", url: "http://example.com/#SECRET@x", expected: "http://example.com/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(tt.url)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, shownURL(u))
		})
	}
}

func TestConnection_Connect_AcceptsAtSign(t *testing.T) {
	urls := make(chan string, 1)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		urls <- r.URL.String()

		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	}))
	defer s.Close()

	conn, err := New("ws://"+s.Listener.Addr().String()+"/pkg@1.0/feed?email=a@b.com#c@d.com", nil)
	require.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	assert.ErrorIs(t, conn.Connect(context.Background()), ErrNormalClosure)
	assert.Equal(t, "/pkg@1.0/feed?email=a@b.com", <-urls)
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
