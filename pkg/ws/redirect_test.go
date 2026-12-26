package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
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
	require.ErrorContains(t, err, `Get "`+s.URL+`/loop": stopped after 10 redirects`)
	assert.NotContains(t, err.Error(), "SECRET")
	assert.EqualValues(t, maxRedirects, requests.Load())
}
