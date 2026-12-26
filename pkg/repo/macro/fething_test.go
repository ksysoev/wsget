package macro

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDownload(t *testing.T) {
	const validConfig = `
version: 1
domains: ["example.com"]
macro:
  test: ["exit"]
`

	tests := []struct {
		name        string
		filepath    string
		mockResp    *http.Response
		mockErr     error
		expectedErr string
		url         string
	}{
		{
			name:     "successful download and save",
			filepath: "macro.yaml",
			mockResp: &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewBufferString(validConfig)),
			},
		},
		{
			name:        "non-200 status code",
			filepath:    "macro.yaml",
			mockResp:    &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(bytes.NewBufferString(""))},
			expectedErr: "fail to download macro: 404 Not Found",
		},
		{
			name:        "invalid config format",
			filepath:    "macro.yaml",
			mockResp:    &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString("invalid yaml"))},
			expectedErr: "fail to download macro: yaml: unmarshal errors",
		},
		{
			name:        "file creation failure",
			filepath:    "/invalid/path/macro.yaml",
			mockResp:    &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(validConfig))},
			expectedErr: "no such file or directory",
		},
		{
			name:     "fail get request",
			filepath: "macro.yaml",

			expectedErr: "connect: connection refused",
			url:         "http://localhost:1234",
		},
		{
			name:     "fail to parse commands",
			filepath: "macro.yaml",
			mockResp: &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(bytes.NewBufferString(`
version: 1
domains: ["example.com"]
macro: 
  test: ["invalid {{ command"]
`)),
			},
			expectedErr: `function "command" not defined`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()

			httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.mockResp.StatusCode)
				_, _ = io.Copy(w, tt.mockResp.Body)
			}))

			t.Cleanup(httpServ.Close)

			url := httpServ.URL
			if tt.url != "" {
				url = tt.url
			}

			err := Download(context.Background(), filepath.Join(tmpDir, tt.filepath), url)

			if tt.expectedErr != "" {
				assert.ErrorContains(t, err, tt.expectedErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// newStallingServer starts a test server that stalls every request until the client gives up.
// With sendHeaders it first sends the status line and the start of a valid macro file, so the stall
// happens while the client reads the body; without it the client waits for the response headers.
// It returns the server's URL and a channel that is closed when the first request arrives.
func newStallingServer(t *testing.T, sendHeaders bool) (url string, started <-chan struct{}) {
	t.Helper()

	reached := make(chan struct{})
	release := make(chan struct{})

	var once sync.Once

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sendHeaders {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "version: 1\n")

			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}

		once.Do(func() { close(reached) })

		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))

	t.Cleanup(func() {
		close(release)
		httpServ.Close()
	})

	return httpServ.URL, reached
}

func TestDownload_StallingServer(t *testing.T) {
	tests := []struct {
		name        string
		sendHeaders bool
	}{
		{name: "stalls before the response headers"},
		{name: "stalls while sending the body", sendHeaders: true},
	}

	for _, tt := range tests {
		t.Run(tt.name+", context cancelled", func(t *testing.T) {
			url, started := newStallingServer(t, tt.sendHeaders)
			path := filepath.Join(t.TempDir(), "macro.yaml")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			done := make(chan error, 1)

			go func() { done <- download(ctx, path, url, time.Minute) }()

			select {
			case <-started:
			case <-time.After(5 * time.Second):
				require.FailNow(t, "the request did not reach the server")
			}

			cancel()

			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
				assert.ErrorContains(t, err, "fail to download macro")
				assert.NotErrorIs(t, err, context.DeadlineExceeded)
			case <-time.After(5 * time.Second):
				require.FailNow(t, "download did not stop after the context was cancelled")
			}

			assert.NoFileExists(t, path)
		})

		t.Run(tt.name+", time limit expired", func(t *testing.T) {
			url, _ := newStallingServer(t, tt.sendHeaders)
			path := filepath.Join(t.TempDir(), "macro.yaml")

			done := make(chan error, 1)

			go func() { done <- download(context.Background(), path, url, 100*time.Millisecond) }()

			select {
			case err := <-done:
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.ErrorContains(t, err, "fail to download macro: timed out after 100ms")
				assert.NotErrorIs(t, err, context.Canceled)
			case <-time.After(5 * time.Second):
				require.FailNow(t, "download did not stop after the time limit")
			}

			assert.NoFileExists(t, path)
		})
	}
}

func TestDownload_SizeLimit(t *testing.T) {
	const (
		validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"
		tooLargeErr = "fail to download macro: file is larger than 1048576 bytes"
	)

	// padded returns a valid macro file of exactly size bytes: the config followed by a YAML comment.
	padded := func(size int) string {
		return validConfig + "#" + strings.Repeat("a", size-len(validConfig)-1)
	}

	tests := []struct {
		name        string
		body        string
		expectedErr string
		chunked     bool
		endless     bool
	}{
		{name: "file of exactly the limit", body: padded(maxDownloadSize)},
		{name: "file of exactly the limit, no content length", body: padded(maxDownloadSize), chunked: true},
		{name: "file one byte over the limit", body: padded(maxDownloadSize + 1), expectedErr: tooLargeErr},
		{
			name:        "file one byte over the limit, no content length",
			body:        padded(maxDownloadSize + 1),
			chunked:     true,
			expectedErr: tooLargeErr,
		},
		{name: "endless file", body: padded(64 << 10), endless: true, expectedErr: tooLargeErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tt.chunked && !tt.endless {
					w.Header().Set("Content-Length", strconv.Itoa(len(tt.body)))
				}

				for {
					if _, err := io.WriteString(w, tt.body); err != nil || !tt.endless {
						return
					}

					if r.Context().Err() != nil {
						return
					}
				}
			}))
			t.Cleanup(httpServ.Close)

			path := filepath.Join(t.TempDir(), "macro.yaml")
			done := make(chan error, 1)

			go func() { done <- download(context.Background(), path, httpServ.URL, time.Minute) }()

			var err error

			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				require.FailNow(t, "download did not stop at the size limit")
			}

			if tt.expectedErr != "" {
				require.EqualError(t, err, tt.expectedErr)
				assert.NoFileExists(t, path)

				return
			}

			require.NoError(t, err)
			assert.FileExists(t, path)
		})
	}
}

func TestDownload_SavesFile(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	path := filepath.Join(t.TempDir(), "macro.yaml")

	require.NoError(t, Download(context.Background(), path, httpServ.URL))

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(saved), "example.com")
	assert.Contains(t, string(saved), httpServ.URL)
}

func TestDownload_RecordsAtSignInPath(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/pkg@1.0/macro.yaml", r.URL.Path)

		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	path := filepath.Join(t.TempDir(), "macro.yaml")

	require.NoError(t, Download(context.Background(), path, httpServ.URL+"/pkg@1.0/macro.yaml"))

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(saved), "source: "+httpServ.URL+"/pkg@1.0/macro.yaml\n")
}

func TestDownload_AcceptsAtSignAfterPath(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/pkg/macro.yaml?email=a@b.com", r.URL.String())

		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	path := filepath.Join(t.TempDir(), "macro.yaml")

	require.NoError(t, Download(context.Background(), path, httpServ.URL+"/pkg/macro.yaml?email=a@b.com#c@d.com"))

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(saved), "source: "+httpServ.URL+"/pkg/macro.yaml\n")
}

func TestDownload_KeepsURLSecretsOutOfFile(t *testing.T) {
	const validConfig = "version: 1\nsource: old\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	var gotQuery, gotUser, gotPassword string

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		gotUser, gotPassword, _ = r.BasicAuth()

		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	path := filepath.Join(t.TempDir(), "macro.yaml")
	host := strings.TrimPrefix(httpServ.URL, "http://")

	require.NoError(t, Download(context.Background(), path, "http://alice:PASSWORD@"+host+"/macro.yaml?token=SECRET#FRAGMENT"))

	// The server still needs the secrets to authorize the request.
	assert.Equal(t, "token=SECRET", gotQuery)
	assert.Equal(t, "alice", gotUser)
	assert.Equal(t, "PASSWORD", gotPassword)

	file, err := os.Open(path)
	require.NoError(t, err)

	t.Cleanup(func() { _ = file.Close() })

	cfg, err := newConfig(file)
	require.NoError(t, err)
	assert.Equal(t, httpServ.URL+"/macro.yaml", cfg.Source)
}

func TestDownload_KeepsURLSecretsFromRedirectTargets(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	type request struct {
		url     string
		referer []string
		hasAuth bool
	}

	requests := make(chan request, 3)

	// serve starts a server that records every request before it answers with handler, and returns its URL.
	serve := func(handler http.HandlerFunc) string {
		httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _, hasAuth := r.BasicAuth()
			requests <- request{url: r.URL.String(), referer: r.Header.Values("Referer"), hasAuth: hasAuth}

			handler(w, r)
		}))
		t.Cleanup(httpServ.Close)

		return httpServ.URL
	}

	last := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, validConfig) })
	middle := serve(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, last+"/last.yaml", http.StatusFound)
	})
	first := serve(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, middle+"/middle.yaml?signature=SECRET", http.StatusFound)
	})

	path := filepath.Join(t.TempDir(), "macro.yaml")
	host := strings.TrimPrefix(first, "http://")

	require.NoError(t, Download(context.Background(), path, "http://alice:PASSWORD@"+host+"/first.yaml?token=SECRET"))
	assert.FileExists(t, path)

	require.Len(t, requests, 3)
	assert.Equal(t, request{url: "/first.yaml?token=SECRET", hasAuth: true}, <-requests)
	assert.Equal(t, request{url: "/middle.yaml?signature=SECRET"}, <-requests)
	assert.Equal(t, request{url: "/last.yaml"}, <-requests)
}

func TestDownload_RedirectSchemes(t *testing.T) {
	const (
		validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"
		oldConfig   = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  old: [\"exit\"]\n"
	)

	tests := []struct {
		name string
		// schemes are the schemes of the servers in the order they redirect to each other. The last one has the file.
		schemes []string
		// requests is the number of servers that must get a request.
		requests int
		refused  bool
	}{
		{name: "http without a redirect", schemes: []string{"http"}, requests: 1},
		{name: "https to https", schemes: []string{"https", "https"}, requests: 2},
		{name: "http to http", schemes: []string{"http", "http"}, requests: 2},
		{name: "http to https", schemes: []string{"http", "https"}, requests: 2},
		{name: "https to http", schemes: []string{"https", "http"}, requests: 1, refused: true},
		{name: "https to https to http", schemes: []string{"https", "https", "http"}, requests: 2, refused: true},
		{name: "http to https to http", schemes: []string{"http", "https", "http"}, requests: 2, refused: true},
		{name: "https to http to https", schemes: []string{"https", "http", "https"}, requests: 1, refused: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32

			handler := func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)

				_, _ = io.WriteString(w, validConfig)
			}

			var target string

			// The servers start from the last one, because each needs the address of the next.
			for _, scheme := range slices.Backward(tt.schemes) {
				httpServ := httptest.NewUnstartedServer(http.HandlerFunc(handler))
				if scheme == "https" {
					httpServ.StartTLS()
					trustServer(t, httpServ)
				} else {
					httpServ.Start()
				}

				t.Cleanup(httpServ.Close)

				location := scheme + "://alice:PASSWORD@" + httpServ.Listener.Addr().String() + "/macro.yaml?token=SECRET"
				target = location

				handler = func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)

					http.Redirect(w, r, location, http.StatusFound)
				}
			}

			dir := t.TempDir()
			newPath := filepath.Join(dir, "new.yaml")

			err := Download(context.Background(), newPath, target)

			assert.EqualValues(t, tt.requests, requests.Load())

			if !tt.refused {
				require.NoError(t, err)
				assert.FileExists(t, newPath)

				return
			}

			require.ErrorIs(t, err, errInsecureRedirect)
			assert.ErrorContains(t, err, "from https to http")
			assert.ErrorContains(t, err, `Get "http://`, "the error must show the refused address")
			assert.NotContains(t, err.Error(), "alice")
			assert.NotContains(t, err.Error(), "PASSWORD")
			assert.NotContains(t, err.Error(), "SECRET")
			assert.NoFileExists(t, newPath)

			oldPath := filepath.Join(dir, "old.yaml")
			require.NoError(t, os.WriteFile(oldPath, []byte(oldConfig), 0o600))

			require.ErrorIs(t, Download(context.Background(), oldPath, target), errInsecureRedirect)

			saved, err := os.ReadFile(oldPath)
			require.NoError(t, err)
			assert.Equal(t, oldConfig, string(saved))
		})
	}
}

// trustServer makes the default HTTP transport, which downloads use, accept the certificate of httpServ until the test ends.
// All servers of httptest have the same certificate. The test must not run in parallel with others.
func trustServer(t *testing.T, httpServ *httptest.Server) {
	t.Helper()

	original := http.DefaultTransport
	http.DefaultTransport = httpServ.Client().Transport

	t.Cleanup(func() { http.DefaultTransport = original })
}

func TestDownload_KeepsURLSecretsOutOfErrors(t *testing.T) {
	const (
		invalidURL = "fail to download macro: invalid URL: it must look like https://example.com/macro.yaml, " +
			"with special characters percent-encoded"

		// Nothing listens on this address, so it refuses connections.
		refused = "127.0.0.1:1"
	)

	// redirectTo starts a server that redirects every request to location and returns its URL.
	redirectTo := func(location string) string {
		httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(httpServ.Close)

		return httpServ.URL
	}

	loop := redirectTo("/loop.yaml?token=SECRET")

	tests := []struct {
		name     string
		url      string
		expected string
	}{
		{
			name:     "refused connection",
			url:      "http://SECRET:SECRET@" + refused + "/m.yaml?token=SECRET#SECRET",
			expected: `fail to download macro: Get "http://127.0.0.1:1/m.yaml": dial tcp 127.0.0.1:1: `,
		},
		{
			name:     "redirect to an address that fails",
			url:      redirectTo("http://SECRET@127.0.0.1:1/other.yaml?signature=SECRET"),
			expected: `fail to download macro: Get "http://127.0.0.1:1/other.yaml": dial tcp 127.0.0.1:1: `,
		},
		{
			name:     "password in the path",
			url:      "http://" + refused + "/en:SECRET@example.com/m.yaml",
			expected: `fail to download macro: Get "http://` + refused + `/***@example.com/m.yaml": dial tcp ` + refused,
		},
		{
			name:     "redirect to an address with a password in the path",
			url:      redirectTo("http://" + refused + "/en:SECRET@example.com/m.yaml"),
			expected: `fail to download macro: Get "http://` + refused + `/***@example.com/m.yaml": dial tcp ` + refused,
		},
		{
			name:     "password with a slash and a ?",
			url:      "http://" + refused + "/en:SECRET?SECRET@example.com/m.yaml",
			expected: `fail to download macro: Get "http://` + refused + `/***": dial tcp ` + refused,
		},
		{
			name:     "redirect to an address with a password with a slash and a ?",
			url:      redirectTo("http://" + refused + "/en:SECRET?SECRET@example.com/m.yaml"),
			expected: `fail to download macro: Get "http://` + refused + `/***": dial tcp ` + refused,
		},
		{
			name:     "password with a slash and a #",
			url:      "http://" + refused + "/en:SECRET#SECRET@example.com/m.yaml",
			expected: `fail to download macro: Get "http://` + refused + `/***": dial tcp ` + refused,
		},
		{
			name:     "redirect to an address with a password with a slash and a #",
			url:      redirectTo("http://" + refused + "/en:SECRET#SECRET@example.com/m.yaml"),
			expected: `fail to download macro: Get "http://` + refused + `/***": dial tcp ` + refused,
		},
		{
			name:     "redirect to an invalid address",
			url:      redirectTo("http://127.0.0.1:1/%zz?token=SECRET"),
			expected: "fail to download macro: server redirected to an invalid URL",
		},
		{
			name:     "redirect to an address without a scheme",
			url:      redirectTo("SECRET:x@127.0.0.1:1/m.yaml"),
			expected: "fail to download macro: server redirected to an invalid URL",
		},
		{
			name:     "too many redirects",
			url:      loop + "/m.yaml?token=SECRET",
			expected: `fail to download macro: Get "` + loop + `/loop.yaml": stopped after 10 redirects`,
		},
		{name: "invalid host", url: "http://SECRET@[::1/m.yaml?token=SECRET", expected: invalidURL},
		{name: "unescaped slash in the password", url: "http://user:SECRET/SECRET@127.0.0.1:1/m.yaml", expected: invalidURL},
		{name: "control character", url: "http://127.0.0.1:1/m.yaml?token=SECRET\n", expected: invalidURL},
		{name: "no scheme", url: "SECRET:SECRET@127.0.0.1:1/m.yaml", expected: invalidURL},
		{name: "no slashes after the scheme", url: "http:SECRET@127.0.0.1:1/m.yaml", expected: invalidURL},
		{name: "no host", url: "http:///SECRET@127.0.0.1:1/m.yaml", expected: invalidURL},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "macro.yaml")

			err := Download(context.Background(), path, tt.url)

			require.ErrorContains(t, err, tt.expected)
			assert.NotContains(t, strings.ToUpper(err.Error()), "SECRET")
			assert.NoFileExists(t, path)
		})
	}
}

// roundTripFunc is a function that serves as an http.RoundTripper.
type roundTripFunc func(req *http.Request) (*http.Response, error)

// RoundTrip calls f.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDownload_HidesPathAfterRedirect(t *testing.T) {
	// The first address has an @ in its fragment, and one more redirect than allowed follows.
	tooMany := slices.Repeat([]string{"http://example.com/en:SECRET"}, maxRedirects+1)
	tooMany[0] += "#SECRET@example.org/m.yaml"

	tests := []struct {
		cause    error
		name     string
		expected string
		// reason is the text of the error after the address.
		reason string
		// urls are the addresses of the chain: each but the last redirects to the next one, and the last one fails.
		urls []string
	}{
		{
			name: "fragment dropped",
			urls: []string{
				"http://example.com/en:SECRET#SECRET@example.org/feed",
				"https://example.com/en:SECRET",
			},
			expected: "https://example.com/***",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "query string dropped",
			urls: []string{
				"http://example.com/en:SECRET?SECRET@example.org/feed",
				"https://example.com/en:SECRET",
			},
			expected: "https://example.com/***",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "relative address",
			urls: []string{
				"http://example.com/en:SECRET#SECRET@example.org/feed",
				"/en:SECRET/",
			},
			expected: "http://example.com/***",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "@ only in the first of several",
			urls: []string{
				"http://example.com/en:SECRET#SECRET@example.org/feed",
				"http://example.com/a",
				"http://example.net/b",
			},
			expected: "http://example.net/***",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "@ only in the middle",
			urls: []string{
				"http://example.com/a",
				"http://example.com/en:SECRET?SECRET@example.org/feed",
				"http://example.net/SECRET",
			},
			expected: "http://example.net/***",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "@ in the path of the last address too",
			urls: []string{
				"http://example.com/en:SECRET?SECRET@example.org/feed",
				"http://example.com/en:SECRET@SECRET",
			},
			expected: "http://example.com/***",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "no @",
			urls: []string{
				"http://example.com/a?t=SECRET#SECRET",
				"http://example.com/b",
			},
			expected: "http://example.com/b",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "percent-encoded @",
			urls: []string{
				"http://example.com/a?t=SECRET%40x#SECRET%40x",
				"http://example.com/b",
			},
			expected: "http://example.com/b",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "@ only in the path of the last address",
			urls: []string{
				"http://example.com/a",
				"http://example.com/SECRET@example.org/feed",
			},
			expected: "http://example.com/***@example.org/feed",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "@ only in the path of the first address",
			urls: []string{
				"http://example.com/pkg@1.0/feed",
				"http://example.com/b",
			},
			expected: "http://example.com/b",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "empty path",
			urls: []string{
				"http://example.com/a?t=SECRET@x",
				"http://example.net",
			},
			expected: "http://example.net",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "only a slash",
			urls: []string{
				"http://example.com/a#SECRET@x",
				"http://example.net/",
			},
			expected: "http://example.net/",
			cause:    syscall.ECONNREFUSED,
		},
		{
			name: "refused redirect from https to http",
			urls: []string{
				"https://example.com/en:SECRET?SECRET@example.org/m.yaml",
				"http://example.com/en:SECRET",
			},
			expected: "http://example.com/***",
			cause:    errInsecureRedirect,
		},
		{
			name:     "too many redirects",
			urls:     tooMany,
			expected: "http://example.com/***",
			reason:   "stopped after 10 redirects",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := http.DefaultTransport

			t.Cleanup(func() { http.DefaultTransport = original })

			requests := 0

			// The addresses do not exist: this answers in place of their servers.
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++

				if requests == len(tt.urls) {
					return nil, syscall.ECONNREFUSED
				}

				header := http.Header{"Location": {tt.urls[requests]}}

				return &http.Response{StatusCode: http.StatusFound, Header: header, Body: http.NoBody, Request: req}, nil
			})

			path := filepath.Join(t.TempDir(), "macro.yaml")

			err := Download(context.Background(), path, tt.urls[0])

			reason := tt.reason
			if tt.cause != nil {
				require.ErrorIs(t, err, tt.cause)

				reason = tt.cause.Error()
			}

			require.EqualError(t, err, `fail to download macro: Get "`+tt.expected+`": `+reason)
			assert.NotContains(t, err.Error(), "SECRET")
			assert.NoFileExists(t, path)
		})
	}
}

func TestDownload_AcceptsAtSignThroughRedirect(t *testing.T) {
	urls := make(chan string, 2)

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		urls <- r.URL.String()

		if r.URL.Path == "/first.yaml" {
			http.Redirect(w, r, "/last.yaml?email=c@d.com", http.StatusFound)

			return
		}

		_, _ = io.WriteString(w, "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n")
	}))
	t.Cleanup(httpServ.Close)

	path := filepath.Join(t.TempDir(), "macro.yaml")

	require.NoError(t, Download(context.Background(), path, httpServ.URL+"/first.yaml?email=a@b.com#a@b.com"))

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(saved), "source: "+httpServ.URL+"/first.yaml\n")

	require.Len(t, urls, 2)
	assert.Equal(t, "/first.yaml?email=a@b.com", <-urls)
	assert.Equal(t, "/last.yaml?email=c@d.com", <-urls)
}

func TestDownload_KeepsEncodedUserNameOutOfErrors(t *testing.T) {
	const expected = `fail to download macro: Get "http://127.0.0.1:1/a%2Fb/m.yaml": dial tcp 127.0.0.1:1: `

	for _, encoded := range []string{"%20", "%2F", "%3F", "%23", "%25", "%40"} {
		// Nothing listens on this address, so it refuses connections.
		refused := "http://SECRET" + encoded + "SECRET:SECRET@127.0.0.1:1/a%2Fb/m.yaml?token=SECRET#SECRET"

		httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", refused)
			w.WriteHeader(http.StatusFound)
		}))
		t.Cleanup(httpServ.Close)

		tests := []struct {
			name string
			url  string
		}{
			{name: "refused connection", url: refused},
			{name: "redirect to an address that refuses connections", url: httpServ.URL},
		}

		for _, tt := range tests {
			t.Run(encoded+" "+tt.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "macro.yaml")

				err := Download(context.Background(), path, tt.url)

				require.ErrorContains(t, err, expected)
				assert.NotContains(t, strings.ToUpper(err.Error()), "SECRET")
				assert.NoFileExists(t, path)
			})
		}
	}
}

func TestDownload_KeepsCauseOfFailedRequest(t *testing.T) {
	err := Download(context.Background(), filepath.Join(t.TempDir(), "macro.yaml"), "http://127.0.0.1:1/m.yaml?token=SECRET")

	var opErr *net.OpError

	require.ErrorAs(t, err, &opErr)
	assert.Equal(t, "dial", opErr.Op)
}

func TestSourceURL(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		expected string
	}{
		{name: "nothing to remove", url: "https://example.com:8080/a/macro.yaml", expected: "https://example.com:8080/a/macro.yaml"},
		{name: "no path", url: "https://example.com?token=SECRET", expected: "https://example.com"},
		{name: "query string", url: "https://example.com/macro.yaml?token=SECRET", expected: "https://example.com/macro.yaml"},
		{name: "empty query string", url: "https://example.com/macro.yaml?", expected: "https://example.com/macro.yaml"},
		{name: "token as user", url: "https://SECRET@example.com/macro.yaml", expected: "https://example.com/macro.yaml"},
		{name: "fragment", url: "https://example.com/macro.yaml#SECRET", expected: "https://example.com/macro.yaml"},
		{name: "escaped path", url: "https://example.com/a%2Fb/my%20macro.yaml?x=1", expected: "https://example.com/a%2Fb/my%20macro.yaml"},
		{name: "@ in the path", url: "https://example.com/pkg@1.0/macro.yaml", expected: "https://example.com/pkg@1.0/macro.yaml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, tt.url, http.NoBody)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, sourceURL(req.URL))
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
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, tt.url, http.NoBody)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, shownURL(req.URL))
		})
	}
}

func TestDownload_FileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	tests := []struct {
		name     string
		mode     os.FileMode // mode of the existing file, 0 when there is none
		expected os.FileMode
		symlink  bool
	}{
		{name: "new file", expected: 0o600},
		{name: "existing file others can read", mode: 0o644, expected: 0o600},
		{name: "existing file others can write", mode: 0o666, expected: 0o600},
		{name: "existing private file", mode: 0o600, expected: 0o600},
		{name: "owner permissions are kept", mode: 0o755, expected: 0o700},
		{name: "target of a symbolic link", mode: 0o644, expected: 0o600, symlink: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "macro.yaml")
			target := path

			if tt.symlink {
				target = filepath.Join(t.TempDir(), "target.yaml")
				require.NoError(t, os.Symlink(target, path))
			}

			if tt.mode != 0 {
				// The old content is longer than the new one, so a leftover would show.
				require.NoError(t, os.WriteFile(target, []byte(strings.Repeat("# old\n", 100)), 0o600))
				// Chmod sets the mode exactly, whatever the umask is.
				require.NoError(t, os.Chmod(target, tt.mode))
			}

			require.NoError(t, Download(context.Background(), path, httpServ.URL))

			info, err := os.Lstat(target)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, info.Mode().Perm())

			saved, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Contains(t, string(saved), "example.com")
			assert.NotContains(t, string(saved), "# old")

			if tt.symlink {
				link, err := os.Lstat(path)
				require.NoError(t, err)
				assert.Equal(t, os.ModeSymlink, link.Mode().Type())
			}
		})
	}
}

// fakeFile is an open file that reports a fixed mode and whose operations can fail.
type fakeFile struct {
	os.FileInfo
	chmodErr error
	writeErr error
	closeErr error
	bytes.Buffer
	mode   os.FileMode
	closed bool
}

func (f *fakeFile) Stat() (os.FileInfo, error) { return f, nil }

func (f *fakeFile) Mode() os.FileMode { return f.mode }

func (f *fakeFile) Chmod(mode os.FileMode) error {
	if f.chmodErr != nil {
		return f.chmodErr
	}

	f.mode = f.mode.Type() | mode

	return nil
}

func (f *fakeFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}

	return f.Buffer.Write(p)
}

func (f *fakeFile) Close() error {
	f.closed = true

	return f.closeErr
}

func TestSaveConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	const deviceMode = os.ModeDevice | 0o666

	tests := []struct {
		file         *fakeFile
		name         string
		expectedErr  string
		expectedMode os.FileMode
		notPrivate   bool
	}{
		{name: "file is restricted", file: &fakeFile{mode: 0o644}, expectedMode: 0o600},
		{name: "device keeps its mode", file: &fakeFile{mode: deviceMode, chmodErr: os.ErrPermission}, expectedMode: deviceMode},
		{
			name:         "file that cannot be restricted is saved",
			file:         &fakeFile{mode: 0o644, chmodErr: os.ErrPermission},
			expectedMode: 0o644,
			expectedErr:  ErrNotPrivate.Error() + ": permission denied",
			notPrivate:   true,
		},
		{
			name:         "failed write is not reported as saved",
			file:         &fakeFile{mode: 0o644, chmodErr: os.ErrPermission, writeErr: io.ErrShortWrite},
			expectedMode: 0o644,
			expectedErr:  "fail to write macro: yaml: write error: short write",
		},
		{
			name:         "failed close is not reported as saved",
			file:         &fakeFile{mode: 0o644, chmodErr: os.ErrPermission, closeErr: io.ErrClosedPipe},
			expectedMode: 0o644,
			expectedErr:  "fail to close file: io: read/write on closed pipe",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := saveConfig(tt.file, &config{Version: "1", Domains: []string{"example.com"}})

			if tt.expectedErr != "" {
				require.EqualError(t, err, tt.expectedErr)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tt.notPrivate, errors.Is(err, ErrNotPrivate))
			assert.Equal(t, tt.expectedMode, tt.file.mode)
			assert.True(t, tt.file.closed)

			if tt.file.writeErr == nil {
				assert.Contains(t, tt.file.String(), "example.com")
			}
		})
	}
}

func TestDownload_DuplicateMacro(t *testing.T) {
	const (
		downloaded   = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"
		otherMacro   = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  other: [\"exit\"]\n"
		subdomain    = "version: 1\ndomains: [\"api.example.com\"]\nmacro:\n  test: [\"exit\"]\n"
		otherDomain  = "version: 1\ndomains: [\"example.org\"]\nmacro:\n  test: [\"exit\"]\n"
		duplicateErr = `fail to save macro: macro "test" is already defined for "example.com" in file `
	)

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, downloaded)
	}))
	t.Cleanup(httpServ.Close)

	tests := []struct {
		files       map[string]string
		name        string
		expectedErr string
	}{
		{name: "yaml file", files: map[string]string{"one.yaml": downloaded}, expectedErr: duplicateErr + `"one.yaml"`},
		{name: "yml file", files: map[string]string{"one.yml": downloaded}, expectedErr: duplicateErr + `"one.yml"`},
		{
			name:        "replaced file does not hide another one",
			files:       map[string]string{"macro.yaml": otherMacro, "one.yaml": downloaded},
			expectedErr: duplicateErr + `"one.yaml"`,
		},
		{
			name:        "broken file does not hide another one",
			files:       map[string]string{"broken.yaml": "broken", "one.yaml": downloaded},
			expectedErr: duplicateErr + `"one.yaml"`,
		},
		{name: "replaced file", files: map[string]string{"macro.yaml": downloaded}},
		{name: "replaced file with the same duplicate", files: map[string]string{"macro.yaml": downloaded, "one.yaml": subdomain}},
		{name: "broken replaced file", files: map[string]string{"macro.yaml": "broken"}},
		{name: "other macro", files: map[string]string{"one.yaml": otherMacro}},
		{name: "other domain", files: map[string]string{"one.yaml": otherDomain}},
		{name: "file that sessions ignore", files: map[string]string{"one.yaml.bak": downloaded}},
		{name: "broken file", files: map[string]string{"one.yaml": "broken"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "macro.yaml")

			for name, content := range tt.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
			}

			err := Download(context.Background(), path, httpServ.URL)

			if tt.expectedErr == "" {
				require.NoError(t, err)

				saved, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Contains(t, string(saved), "source: "+httpServ.URL)

				return
			}

			require.EqualError(t, err, tt.expectedErr)

			// An existing file at the path keeps its content.
			if content, ok := tt.files["macro.yaml"]; ok {
				saved, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, content, string(saved))
			} else {
				assert.NoFileExists(t, path)
			}
		})
	}
}

func TestDownload_ReplacesFileWithOtherCase(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "macro.yaml"), []byte(validConfig), 0o600))

	path := filepath.Join(dir, "MACRO.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Skip("the file system is case-sensitive")
	}

	assert.NoError(t, Download(context.Background(), path, httpServ.URL))
}
