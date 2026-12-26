//go:build e2e

package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHeaders_ReachServer(t *testing.T) {
	const defaultUserAgent = "wsget/" + testVersion

	tests := []struct {
		want map[string][]string
		name string
		args []string
	}{
		{
			name: "default user agent",
			want: map[string][]string{"User-Agent": {defaultUserAgent}},
		},
		{
			name: "several headers",
			args: []string{"-H", "X-First: one", "-H", "X-Second: two"},
			want: map[string][]string{
				"User-Agent": {defaultUserAgent},
				"X-First":    {"one"},
				"X-Second":   {"two"},
			},
		},
		{
			name: "same header twice",
			args: []string{"-H", "X-Same: one", "-H", "X-Same: two"},
			want: map[string][]string{"X-Same": {"one", "two"}},
		},
		{
			name: "commas and double quotes",
			args: []string{"-H", `Authorization: Digest username="bob", response="x"`, "-H", "Cookie: a, b", "-H", "X-First: 1,X-Second: 2"},
			want: map[string][]string{
				"Authorization": {`Digest username="bob", response="x"`},
				"Cookie":        {"a, b"},
				"X-First":       {"1,X-Second: 2"},
				"X-Second":      nil,
			},
		},
		{
			name: "empty header",
			args: []string{"-H", "", "-H", "X-First: one"},
			want: map[string][]string{"X-First": {"one"}},
		},
		{
			name: "custom user agent",
			args: []string{"-H", "User-Agent: custom/1.0"},
			want: map[string][]string{"User-Agent": {"custom/1.0"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, push())

			res := runWsget(t, append([]string{srv.url}, tt.args...)...)

			require.Equal(t, 0, res.exitCode, res.output())

			headers := srv.headers()
			for name, values := range tt.want {
				assert.Equal(t, values, headers.Values(name), name)
			}
		})
	}
}

func TestConnect_KeepsURLSecretsOutOfErrors(t *testing.T) {
	// Nothing listens on this address, so it refuses connections.
	const refused = "127.0.0.1:1"

	tests := []struct {
		name   string
		url    string
		reason string
	}{
		{
			name:   "refused connection",
			url:    "ws://alice:PASSWORD@" + refused + "/feed?token=SECRET",
			reason: `Get "ws://` + refused + `/feed": dial tcp ` + refused + `: `,
		},
		{
			name:   "password in the path",
			url:    "ws://" + refused + "/alice:PASSWORD@example.com/feed?token=SECRET",
			reason: `Get "ws://` + refused + `/***@example.com/feed": dial tcp ` + refused + `: `,
		},
		{
			name:   "password with a slash and a ?",
			url:    "ws://" + refused + "/alice:PASS?WORD@example.com/feed",
			reason: `Get "ws://` + refused + `/***": dial tcp ` + refused + `: `,
		},
		{
			name:   "password with a slash and a #",
			url:    "ws://" + refused + "/alice:PASS#WORD@example.com/feed",
			reason: `Get "ws://` + refused + `/***": dial tcp ` + refused + `: `,
		},
		{
			name:   "malformed address",
			url:    "ws://alice:PASS/WORD@" + refused + "/feed?token=SECRET",
			reason: "invalid URL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := runWsget(t, tt.url, "-r", "x")

			assert.Equal(t, 1, res.exitCode, res.output())
			assert.Contains(t, res.stderr, tt.reason)

			for _, secret := range []string{"alice", "PASS", "WORD", "SECRET"} {
				assert.NotContains(t, res.stdout+res.stderr, secret)
			}
		})
	}
}

func TestConnect_KeepsURLSecretsOutOfErrorsAfterRedirect(t *testing.T) {
	// Nothing listens on this address, so it refuses connections.
	const refused = "127.0.0.1:1"

	for _, separator := range []string{"?", "#"} {
		t.Run("password with a slash and a "+separator, func(t *testing.T) {
			url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				// The same path, without the query string or fragment.
				http.Redirect(w, r, "http://"+refused+"/alice:PASS", http.StatusFound)
			})

			res := runWsget(t, "ws"+strings.TrimPrefix(url, "http")+"/alice:PASS"+separator+"WORD@example.com/feed", "-r", "x")

			assert.Equal(t, 1, res.exitCode, res.output())
			assert.Contains(t, res.stderr, `Get "ws://`+refused+`/***": dial tcp `+refused+`: `)

			for _, secret := range []string{"alice", "PASS", "WORD"} {
				assert.NotContains(t, res.stdout+res.stderr, secret)
			}
		})
	}
}

func TestConnect_KeepsHeaderSecretsOutOfErrors(t *testing.T) {
	tests := []struct {
		name   string
		header string
		reason string
	}{
		{name: "no colon", header: "Authorization Bearer SECRET", reason: `it must look like "Name: value"`},
		{name: "colon only in the credentials", header: "Authorization Basic SECRET:PASSWORD", reason: `it must look like "Name: value"`},
		{name: "double quotes and no colon", header: `Authorization Digest username="SECRET", response="PASSWORD"`, reason: `it must look like "Name: value"`},
		{name: "line break", header: "Authorization: SECRET\nPASSWORD", reason: "it must not contain a line break"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, silent)

			res := runWsget(t, srv.url, "-H", tt.header, "-r", "x")

			assertFailure(t, res, "invalid header: "+tt.reason)

			for _, secret := range []string{"SECRET", "PASSWORD"} {
				assert.NotContains(t, res.stdout+res.stderr, secret)
			}
		})
	}
}

func TestConnect_KeepsURLSecretsFromRedirectTarget(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{name: "no referer"},
		{
			name: "referer of the user",
			args: []string{"-H", "Referer: https://example.com/page"},
			want: []string{"https://example.com/page"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := startServer(t, push(text("hello")))
			url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.url+"/feed", http.StatusFound)
			})

			res := runWsget(t, append([]string{"ws" + strings.TrimPrefix(url, "http") + "/feed?token=SECRET"}, tt.args...)...)

			require.Equal(t, 0, res.exitCode, res.output())
			assert.Contains(t, res.stdout, "hello")
			assert.Equal(t, tt.want, target.headers().Values("Referer"))
		})
	}
}

func TestConnect_KeepsHeadersFromRedirectTarget(t *testing.T) {
	target := startServer(t, push(text("hello")))
	// The target accepts only its own origin.
	origin := "http" + strings.TrimPrefix(target.url, "ws")
	firstHeaders := make(chan http.Header, 1)
	url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		firstHeaders <- r.Header.Clone()

		// The target listens on another port of the same address.
		http.Redirect(w, r, target.url, http.StatusFound)
	})

	res := runWsget(t, "ws"+strings.TrimPrefix(url, "http"),
		"-H", "X-Api-Key: SECRET", "-H", "Authorization: Bearer SECRET", "-H", "Origin: "+origin, "-H", "User-Agent: custom/1.0")

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Contains(t, res.stdout, "hello")
	assert.Equal(t, "Warning: redirected to another port, not sending: Authorization, X-Api-Key\n"+closeNotice, res.stderr)

	first := <-firstHeaders
	assert.Equal(t, "SECRET", first.Get("X-Api-Key"))
	assert.Equal(t, "Bearer SECRET", first.Get("Authorization"))

	headers := target.headers()
	assert.NotContains(t, headers, "X-Api-Key")
	assert.NotContains(t, headers, "Authorization")
	assert.Equal(t, origin, headers.Get("Origin"))
	assert.Equal(t, "custom/1.0", headers.Get("User-Agent"))
}

func TestVerbose_PrintsHandshake(t *testing.T) {
	srv := startServer(t, push(text("hello")))

	res := runWsget(t, srv.url, "-v", "-H", "X-Custom: value")

	assert.Equal(t, 0, res.exitCode)
	assert.Equal(t, closeNotice, res.stderr)

	request, rest, found := strings.Cut(res.stdout, "\n\n")
	require.True(t, found, res.output())

	response, rest, found := strings.Cut(rest, "\n\n")
	require.True(t, found, res.output())

	assert.Regexp(t, `^> GET http://127\.0\.0\.1:\d+ HTTP/1\.1\n`, request)
	assert.Contains(t, request, "\n> User-Agent: wsget/"+testVersion)
	assert.Contains(t, request, "\n> X-Custom: value")

	assert.Regexp(t, `^< HTTP/1\.1 101 Switching Protocols\n`, response)
	assert.Contains(t, response, "\n< Upgrade: websocket")

	assert.True(t, strings.HasSuffix(rest, "\n<-\nhello\n"), res.output())
}

func TestMaxSize_LimitsMessages(t *testing.T) {
	const limit = 16

	fits := strings.Repeat("a", limit)
	srv := startServer(t, push(text(fits), text(strings.Repeat("b", limit+1)), text("never printed")))

	res := runWsget(t, srv.url, "-s", "16")

	assert.Equal(t, 1, res.exitCode)
	assert.Equal(t, "<-\n"+fits+"\n", res.stdout)
	assert.Contains(t, res.stderr, "Error: ")
	assert.Contains(t, res.stderr, "read limited")
}

func TestTLS_SelfSignedCertificate(t *testing.T) {
	args := []string{"-r", "hello", "-w", "5"}

	t.Run("fails by default", func(t *testing.T) {
		srv := startTLSServer(t, echo)

		res := runWsget(t, append([]string{srv.url}, args...)...)

		assert.Equal(t, 1, res.exitCode)
		assert.Empty(t, res.stdout)
		assert.Contains(t, res.stderr, "failed to verify certificate")
		assert.Empty(t, srv.messages())
	})

	t.Run("works with -k", func(t *testing.T) {
		srv := startTLSServer(t, echo)
		require.True(t, strings.HasPrefix(srv.url, "wss://"), srv.url)

		res := runWsget(t, append([]string{srv.url, "-k"}, args...)...)

		assert.Equal(t, 0, res.exitCode)
		assert.Equal(t, "->\nhello\n<-\nhello\n", res.stdout)
		assert.Empty(t, res.stderr)
		assert.Equal(t, []message{text("hello")}, srv.messages())
	})
}
