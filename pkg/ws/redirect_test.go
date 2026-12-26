package ws

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnection_Connect_KeepsURLSecretsFromRedirectTargets(t *testing.T) {
	tests := []struct {
		name     string
		headers  []string
		expected []string
	}{
		{name: "no referer"},
		{
			name:     "referer of the user",
			headers:  []string{"referer: https://example.com/page"},
			expected: []string{"https://example.com/page"},
		},
		{
			name:     "empty referer of the user",
			headers:  []string{"Referer:"},
			expected: []string{""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			type request struct {
				url     string
				referer []string
			}

			requests := make(chan request, 3)

			// serve starts a server that records every request before it answers with handler, and returns its URL.
			serve := func(handler http.HandlerFunc) string {
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests <- request{url: r.URL.String(), referer: r.Header["Referer"]}

					handler(w, r)
				}))
				t.Cleanup(s.Close)

				return "ws" + strings.TrimPrefix(s.URL, "http")
			}

			last := serve(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}

				_ = c.Close(websocket.StatusNormalClosure, "")
			})
			middle := serve(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, last+"/last", http.StatusFound)
			})
			first := serve(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, middle+"/middle?signature=SECRET", http.StatusFound)
			})

			conn, err := New(first+"/first?token=SECRET", &Options{Headers: tt.headers})
			require.NoError(t, err)

			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			require.ErrorIs(t, conn.Connect(context.Background()), ErrNormalClosure)

			require.Len(t, requests, 3)
			assert.Equal(t, request{url: "/first?token=SECRET", referer: tt.expected}, <-requests)
			assert.Equal(t, request{url: "/middle?signature=SECRET", referer: tt.expected}, <-requests)
			assert.Equal(t, request{url: "/last", referer: tt.expected}, <-requests)
		})
	}
}

func TestConnection_Connect_LimitsRedirects(t *testing.T) {
	var requests atomic.Int32

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Without a limit the client would never stop, so the server ends the loop later.
		if requests.Add(1) > 2*maxRedirects {
			w.WriteHeader(http.StatusNotFound)

			return
		}

		http.Redirect(w, r, "/loop?token=SECRET", http.StatusFound)
	}))
	defer s.Close()

	conn, err := New("ws"+strings.TrimPrefix(s.URL, "http")+"/?token=SECRET", nil)
	require.NoError(t, err)

	conn.SetOnMessage(func(context.Context, []byte, bool) {})

	err = conn.Connect(context.Background())
	require.ErrorContains(t, err, `Get "ws`+strings.TrimPrefix(s.URL, "http")+`/loop": stopped after 10 redirects`)
	assert.NotContains(t, err.Error(), "SECRET")
	assert.EqualValues(t, maxRedirects, requests.Load())
}

// roundTripFunc is a function that serves as an http.RoundTripper.
type roundTripFunc func(req *http.Request) (*http.Response, error)

// RoundTrip calls f.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestConnection_Connect_DropsHeadersOnRedirect(t *testing.T) {
	const (
		toHost = "Warning: redirected to another host, not sending: Authorization, Content-Type, Cookie, X-Api-Key\n"
		toPort = "Warning: redirected to another port, not sending: Authorization, Content-Type, Cookie, X-Api-Key\n"
		toWS   = "Warning: redirected from wss to ws, not sending: Authorization, Content-Type, Cookie, X-Api-Key\n"
	)

	tests := []struct {
		name string
		// warning is the whole output for warnings.
		warning string
		// urls are the addresses of the chain: each but the last redirects to the next one.
		urls []string
		// kept is the number of requests that get all headers.
		kept int
	}{
		{name: "another host", urls: []string{"wss://example.com/", "wss://example.org/"}, kept: 1, warning: toHost},
		{name: "subdomain", urls: []string{"wss://example.com/", "wss://api.example.com/"}, kept: 1, warning: toHost},
		{name: "parent domain", urls: []string{"wss://api.example.com/", "wss://example.com/"}, kept: 1, warning: toHost},
		{name: "another host from ws to wss", urls: []string{"ws://example.com/", "wss://example.org/"}, kept: 1, warning: toHost},
		{name: "another port", urls: []string{"wss://example.com/", "wss://example.com:8443/"}, kept: 1, warning: toPort},
		{name: "wss to ws", urls: []string{"wss://example.com/", "ws://example.com/"}, kept: 1, warning: toWS},
		{name: "wss to ws on the same port", urls: []string{"wss://example.com:8080/", "ws://example.com:8080/"}, kept: 1, warning: toWS},
		{name: "wss to ws with http schemes", urls: []string{"https://example.com/", "http://example.com/"}, kept: 1, warning: toWS},
		{name: "ws to wss from another port", urls: []string{"ws://example.com:8080/", "wss://example.com/"}, kept: 1, warning: toPort},
		{name: "ws to wss to another port", urls: []string{"ws://example.com/", "wss://example.com:8443/"}, kept: 1, warning: toPort},
		{name: "ws on port 443 to wss on port 80", urls: []string{"ws://example.com:443/", "wss://example.com:80/"}, kept: 1, warning: toPort},
		{name: "same host", urls: []string{"wss://example.com/a", "wss://example.com/b"}, kept: 2},
		{name: "relative address", urls: []string{"ws://example.com:8080/a", "/b"}, kept: 2},
		{name: "same host in other letters", urls: []string{"wss://example.com/", "wss://EXAMPLE.com/b"}, kept: 2},
		{name: "same host with the default port", urls: []string{"wss://example.com/", "wss://example.com:443/b"}, kept: 2},
		{name: "same host with an underscore", urls: []string{"wss://my_host.example.com/", "wss://MY_host.example.com/b"}, kept: 2},
		{name: "same internationalized host", urls: []string{"wss://B\u00fccher.example/", "wss://xn--bcher-kva.example/b"}, kept: 2},
		{name: "another internationalized host", urls: []string{"wss://b\u00fccher.example/", "wss://bucher.example/"}, kept: 1, warning: toHost},
		{name: "another IPv6 address", urls: []string{"ws://[::1]/", "ws://[::2]/"}, kept: 1, warning: toHost},
		{name: "same IPv6 address", urls: []string{"ws://[::1]/", "ws://[::1]:80/b"}, kept: 2},
		{name: "ws to wss", urls: []string{"ws://example.com/", "wss://example.com/"}, kept: 2},
		{name: "ws to wss with explicit default ports", urls: []string{"ws://example.com:80/", "wss://example.com:443/"}, kept: 2},
		{name: "ws to wss on the same port", urls: []string{"ws://example.com:8080/", "wss://example.com:8080/"}, kept: 2},
		{
			name:    "back to the first host",
			urls:    []string{"wss://example.com/", "wss://example.org/", "wss://example.com/b", "wss://example.com/c"},
			kept:    1,
			warning: toHost,
		},
		{
			name:    "ws to wss and back",
			urls:    []string{"ws://example.com/", "wss://example.com/", "ws://example.com/b", "wss://example.com/c"},
			kept:    2,
			warning: toWS,
		},
		{
			name:    "same host before another one",
			urls:    []string{"ws://example.com/", "ws://example.com/b", "ws://example.org/", "ws://example.net/"},
			kept:    2,
			warning: toHost,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				requests []http.Header
				warnings bytes.Buffer
			)

			conn, err := New(tt.urls[0], &Options{
				UserAgent: "wsget/test",
				Warnings:  &warnings,
				Headers: []string{
					"X-Api-Key: SECRET", "x-api-key: SECRET2", "Authorization: SECRET", "Cookie: SECRET", "Content-Type: text/plain",
					"Origin: https://app.example.com", "Referer: https://app.example.com/page",
				},
			})
			require.NoError(t, err)

			// The addresses do not exist: this answers in place of their servers.
			conn.opts.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.Header.Clone())

				resp := &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: http.NoBody, Request: req}

				if len(requests) < len(tt.urls) {
					resp.StatusCode = http.StatusFound
					resp.Header.Set("Location", tt.urls[len(requests)])
				}

				return resp, nil
			})
			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			require.ErrorContains(t, conn.Connect(context.Background()), "404")
			require.Len(t, requests, len(tt.urls))

			all := requests[0]
			assert.Equal(t, []string{"SECRET", "SECRET2"}, all["X-Api-Key"])

			withoutUserHeaders := all.Clone()
			for _, name := range []string{"X-Api-Key", "Authorization", "Cookie", "Content-Type"} {
				require.Contains(t, withoutUserHeaders, name)
				withoutUserHeaders.Del(name)
			}

			for i, headers := range requests {
				if i < tt.kept {
					assert.Equal(t, all, headers, "request %d", i)
				} else {
					assert.Equal(t, withoutUserHeaders, headers, "request %d", i)
				}
			}

			assert.Equal(t, tt.warning, warnings.String())
		})
	}
}

func TestNewRedirectCheck_WarnsOnlyAboutDroppedHeaders(t *testing.T) {
	var warnings bytes.Buffer

	check := newRedirectCheck(&warnings)
	first := &http.Request{
		URL:    &url.URL{Scheme: "https", Host: "example.com"},
		Header: http.Header{"Origin": {"https://app.example.com"}, "User-Agent": {"custom/1.0"}, "Upgrade": {"websocket"}},
	}
	next := &http.Request{URL: &url.URL{Scheme: "http", Host: "example.org"}, Header: http.Header{}}

	require.NoError(t, check(next, []*http.Request{first}))
	assert.Equal(t, first.Header, next.Header)
	assert.Empty(t, warnings.String())
}

func TestConnection_Connect_HandshakeAfterRedirect(t *testing.T) {
	accept := func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	}

	tests := []struct {
		from func(http.Handler) *httptest.Server
		to   func(http.Handler) *httptest.Server
		name string
		// sameHost makes the first server redirect to itself, so to is not used.
		sameHost bool
	}{
		{name: "same host", from: httptest.NewServer, sameHost: true},
		{name: "another port", from: httptest.NewServer, to: httptest.NewServer},
		{name: "ws to wss", from: httptest.NewServer, to: httptest.NewTLSServer},
		{name: "wss to ws", from: httptest.NewTLSServer, to: httptest.NewServer},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := make(chan string, 1)
			target := "/feed"

			mux := http.NewServeMux()
			mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
				keys <- r.Header.Get("X-Api-Key")

				accept(w, r)
			})

			if !tt.sameHost {
				last := tt.to(mux)
				defer last.Close()

				target = "ws" + strings.TrimPrefix(last.URL, "http") + "/feed"
			}

			mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target, http.StatusFound)
			})

			first := tt.from(mux)
			defer first.Close()

			// Without a writer for warnings, the headers are dropped silently.
			conn, err := New("ws"+strings.TrimPrefix(first.URL, "http"), &Options{
				Headers:             []string{"X-Api-Key: SECRET"},
				SkipSSLVerification: true,
			})
			require.NoError(t, err)

			conn.SetOnMessage(func(context.Context, []byte, bool) {})

			require.ErrorIs(t, conn.Connect(context.Background()), ErrNormalClosure)

			if tt.sameHost {
				assert.Equal(t, "SECRET", <-keys)
			} else {
				assert.Empty(t, <-keys)
			}
		})
	}
}
