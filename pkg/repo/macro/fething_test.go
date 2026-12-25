package macro

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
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
			name:     "missing directory is created",
			filepath: "macro/macro.yaml",
			mockResp: &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewBufferString(validConfig)),
			},
		},
		{
			name:        "file creation failure",
			filepath:    ".",
			mockResp:    &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(validConfig))},
			expectedErr: "fail to create file",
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

func TestDownload_MacroDirectory(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	tests := []struct {
		name        string
		body        string
		expectedErr string
		blockDir    bool
		wantDir     bool
	}{
		{
			name:    "valid macro creates the directory",
			body:    validConfig,
			wantDir: true,
		},
		{
			name:        "invalid macro leaves no directory",
			body:        "invalid yaml",
			expectedErr: "fail to download macro: yaml: unmarshal errors",
		},
		{
			name:        "directory cannot be created",
			body:        validConfig,
			blockDir:    true,
			expectedErr: "fail to create macro directory",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(httpServ.Close)

			dir := filepath.Join(t.TempDir(), "macro")
			if tt.blockDir {
				require.NoError(t, os.WriteFile(dir, nil, 0o600))
			}

			path := filepath.Join(dir, "macro.yaml")

			err := Download(context.Background(), path, httpServ.URL)

			if tt.expectedErr != "" {
				assert.ErrorContains(t, err, tt.expectedErr)
				assert.NoFileExists(t, path)
			} else {
				require.NoError(t, err)
				assert.FileExists(t, path)
			}

			if tt.wantDir {
				info, err := os.Stat(dir)
				require.NoError(t, err)
				assert.True(t, info.IsDir())
				assert.Equal(t, os.FileMode(macroDirMode), info.Mode().Perm())
			} else if !tt.blockDir {
				assert.NoDirExists(t, dir)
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
