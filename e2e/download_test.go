//go:build e2e

package e2e

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// maxMacroSize is the largest macro file, in bytes, that wsget downloads.
const maxMacroSize = 1 << 20

// serveHTTP starts an HTTP server that answers every request with handler and returns its URL.
// The server stops when the test ends.
func serveHTTP(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return srv.URL
}

// serveMacro starts an HTTP server that answers every request with content and returns its URL.
func serveMacro(t *testing.T, content string) string {
	t.Helper()

	return serveHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, content)
	})
}

// padded returns the macro file content filled up with a comment to size bytes.
func padded(content string, size int) string {
	return content + "#" + strings.Repeat("x", size-len(content)-2) + "\n"
}

// assertNoFiles checks that dir and its subdirectories hold no files.
func assertNoFiles(t *testing.T, dir string) {
	t.Helper()

	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			assert.Fail(t, "unexpected file", path)
		}

		return err
	})
	require.NoError(t, err)
}

func TestDownload_MacroWorksInNextSession(t *testing.T) {
	macro := macroFile(serverDomain, "greet", "send hello {{index .Args 0}}", "wait 5")

	tests := []struct {
		name    string
		content string
		file    string
		args    []string
	}{
		{name: "small file", content: macro, args: []string{"-n", "greet.yaml"}, file: "greet.yaml"},
		{name: "file of the largest size", content: padded(macro, maxMacroSize), args: []string{"-n", "greet.yaml"}, file: "greet.yaml"},
		{name: "no file name", content: macro, file: "default.yaml"},
		{name: "file name without an extension", content: macro, args: []string{"-n", "mymacros"}, file: "mymacros.yaml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()

			args := append([]string{"download", serveMacro(t, tt.content)}, tt.args...)
			res := runWsgetIn(t, configDir, args...)

			assertSuccess(t, res, "")
			assert.Empty(t, res.stdout)
			require.FileExists(t, macroPath(configDir, tt.file))

			srv := startServer(t, echo)

			res = runWsgetIn(t, configDir, srv.url, "-i", writeScript(t, "greet Alice", "exit"))

			assertSuccess(t, res, "")
			assert.Equal(t, []message{text("hello Alice")}, srv.messages())
		})
	}
}

func TestDownload_KeepsURLSecretsPrivate(t *testing.T) {
	configDir := t.TempDir()
	path := macroPath(configDir, "greet.yaml")
	requests := make(chan string, 1)

	url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		requests <- user + ":" + password + " " + r.URL.String()

		_, _ = io.WriteString(w, macroFile(serverDomain, "greet", "send hello"))
	})
	host := strings.TrimPrefix(url, "http://")

	res := runWsgetIn(t, configDir, "download", "http://alice:PASSWORD@"+host+"/greet.yaml?token=SECRET", "-n", "greet.yaml")

	assertSuccess(t, res, "")
	assert.Equal(t, "alice:PASSWORD /greet.yaml?token=SECRET", <-requests)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(saved), "source: "+url+"/greet.yaml\n")
	assert.NotContains(t, string(saved), "alice")
	assert.NotContains(t, string(saved), "PASSWORD")
	assert.NotContains(t, string(saved), "SECRET")
}

func TestDownload_KeepsURLSecretsFromRedirectTarget(t *testing.T) {
	configDir := t.TempDir()
	headers := make(chan http.Header, 1)

	target := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header

		_, _ = io.WriteString(w, macroFile(serverDomain, "greet", "send hello"))
	})
	url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+"/greet.yaml", http.StatusFound)
	})

	res := runWsgetIn(t, configDir, "download", url+"/greet.yaml?token=SECRET", "-n", "greet.yaml")

	assertSuccess(t, res, "")
	assert.FileExists(t, macroPath(configDir, "greet.yaml"))
	assert.NotContains(t, <-headers, "Referer")
}

func TestDownload_RefusesRedirectFromHTTPSToHTTP(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("on macOS, Go ignores SSL_CERT_FILE before 1.27, so wsget cannot trust the local https server")
	}

	var insecureRequests atomic.Int32

	target := serveHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
		insecureRequests.Add(1)

		_, _ = io.WriteString(w, macroFile(serverDomain, "greet", "send hello"))
	})
	host := strings.TrimPrefix(target, "http://")

	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://alice:PASSWORD@"+host+"/greet.yaml?token=SECRET", http.StatusFound)
	}))
	t.Cleanup(secure.Close)

	certFile := filepath.Join(t.TempDir(), "cert.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw})
	require.NoError(t, os.WriteFile(certFile, cert, 0o600))
	t.Setenv("SSL_CERT_FILE", certFile)

	configDir := t.TempDir()
	url := secure.URL + "/greet.yaml?token=SECRET"

	res := runWsgetIn(t, configDir, "download", url, "-n", "greet.yaml")

	assertFailure(t, res, `Get "`+target+`/greet.yaml": refused a redirect that leads from https to http`)
	assert.NotContains(t, res.stderr, "alice")
	assert.NotContains(t, res.stderr, "PASSWORD")
	assert.NotContains(t, res.stderr, "SECRET")
	assertNoFiles(t, configDir)

	path := macroPath(configDir, "greet.yaml")
	existing := macroFile(serverDomain, "greet", "send old")
	require.NoError(t, os.WriteFile(path, []byte(existing), 0o600))

	assertFailure(t, runWsgetIn(t, configDir, "download", url, "-n", "greet.yaml"), "from https to http")

	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, existing, string(saved))
	assert.Zero(t, insecureRequests.Load())
}

func TestDownload_KeepsURLSecretsOutOfErrors(t *testing.T) {
	// Nothing listens on this address, so it refuses connections.
	const refused = "127.0.0.1:1"

	tests := []struct {
		name   string
		url    string
		reason string
	}{
		{
			name:   "refused connection",
			url:    "http://alice:PASSWORD@" + refused + "/greet.yaml?token=SECRET",
			reason: `Get "http://` + refused + `/greet.yaml": dial tcp ` + refused + `: `,
		},
		{
			name:   "refused connection with an encoded slash in the user name",
			url:    "http://alice%2Falice:PASSWORD@" + refused + "/greet.yaml?token=SECRET",
			reason: `Get "http://` + refused + `/greet.yaml": dial tcp ` + refused + `: `,
		},
		{
			name:   "refused connection with an encoded space in the user name",
			url:    "http://alice%20alice:PASSWORD@" + refused + "/greet.yaml?token=SECRET",
			reason: `Get "http://` + refused + `/greet.yaml": dial tcp ` + refused + `: `,
		},
		{
			name:   "password in the path",
			url:    "http://" + refused + "/alice:PASSWORD@example.com/greet.yaml?token=SECRET",
			reason: `Get "http://` + refused + `/***@example.com/greet.yaml": dial tcp ` + refused + `: `,
		},
		{
			name:   "password with a slash and a ?",
			url:    "http://" + refused + "/alice:PASS?WORD@example.com/greet.yaml",
			reason: `Get "http://` + refused + `/***": dial tcp ` + refused + `: `,
		},
		{
			name:   "password with a slash and a #",
			url:    "http://" + refused + "/alice:PASS#WORD@example.com/greet.yaml",
			reason: `Get "http://` + refused + `/***": dial tcp ` + refused + `: `,
		},
		{
			name:   "malformed address",
			url:    "http://alice:PASSWORD/1@" + refused + "/greet.yaml?token=SECRET",
			reason: "invalid URL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()

			res := runWsgetIn(t, configDir, "download", tt.url)

			assertFailure(t, res, tt.reason)

			for _, secret := range []string{"alice", "PASS", "WORD", "SECRET"} {
				assert.NotContains(t, res.stdout+res.stderr, secret)
			}

			assertNoFiles(t, configDir)
		})
	}
}

func TestDownload_KeepsURLSecretsOutOfErrorsAfterRedirect(t *testing.T) {
	// Nothing listens on this address, so it refuses connections.
	const refused = "127.0.0.1:1"

	for _, separator := range []string{"?", "#"} {
		t.Run("password with a slash and a "+separator, func(t *testing.T) {
			configDir := t.TempDir()
			url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				// The same path, without the query string or fragment.
				http.Redirect(w, r, "http://"+refused+"/alice:PASS", http.StatusFound)
			})

			res := runWsgetIn(t, configDir, "download", url+"/alice:PASS"+separator+"WORD@example.com/greet.yaml")

			assertFailure(t, res, `Get "http://`+refused+`/***": dial tcp `+refused+`: `)

			for _, secret := range []string{"alice", "PASS", "WORD"} {
				assert.NotContains(t, res.stdout+res.stderr, secret)
			}

			assertNoFiles(t, configDir)
		})
	}
}

func TestDownload_RejectsFile(t *testing.T) {
	// Every file but the ones with invalid YAML and a null document is a valid macro file apart from the reason it is rejected for.
	valid := macroFile(serverDomain, "greet", "send hello")
	tooLarge := padded(valid, maxMacroSize+1)

	tests := []struct {
		handler http.HandlerFunc
		name    string
		reason  string
	}{
		{
			name: "404 response",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, valid)
			},
			reason: "404 Not Found",
		},
		{
			name: "invalid YAML",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, valid+"  broken: [\n")
			},
			reason: "yaml: ",
		},
		{
			name: "unsupported version",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, strings.Replace(valid, `version: "1"`, `version: "2"`, 1))
			},
			reason: "unsupported macro version: 2",
		},
		{
			name: "null document",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "null\n")
			},
			reason: "unsupported macro version: ",
		},
		{
			name: "too large, size announced",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(tooLarge)))
				_, _ = io.WriteString(w, tooLarge)
			},
			reason: "file is larger than 1048576 bytes",
		},
		{
			name: "too large, size not announced",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tooLarge)
			},
			reason: "file is larger than 1048576 bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()

			res := runWsgetIn(t, configDir, "download", serveHTTP(t, tt.handler), "-n", "greet.yaml")

			assertFailure(t, res, tt.reason)
			assertNoFiles(t, configDir)
		})
	}
}

func TestDownload_RejectsDuplicateMacro(t *testing.T) {
	configDir := t.TempDir()
	url := serveMacro(t, macroFile(serverDomain, "greet", "send hello"))

	assertSuccess(t, runWsgetIn(t, configDir, "download", url, "-n", "one.yaml"), "")

	res := runWsgetIn(t, configDir, "download", url, "-n", "two.yaml")

	assertFailure(t, res, `macro "greet" is already defined for "`+serverDomain+`" in file "one.yaml"`)
	assert.NoFileExists(t, macroPath(configDir, "two.yaml"))

	// The same file name replaces the file.
	assertSuccess(t, runWsgetIn(t, configDir, "download", url, "-n", "one.yaml"), "")

	srv := startServer(t, echo)

	res = runWsgetIn(t, configDir, srv.url, "-i", writeScript(t, "greet", "exit"))

	assertSuccess(t, res, "")
	assert.Equal(t, []message{text("hello")}, srv.messages())
}

func TestDownload_StoppedBySIGINT(t *testing.T) {
	tests := []struct {
		name string
		// sent is the part of the file the server sends before it stalls. It sends no headers without one.
		sent string
	}{
		{name: "before the response"},
		{name: "in the middle of the file", sent: macroFile(serverDomain, "greet", "send hello")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			stalled := make(chan struct{}, 1)

			url := serveHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				if tt.sent != "" {
					_, _ = io.WriteString(w, tt.sent)
					_ = http.NewResponseController(w).Flush()
				}

				stalled <- struct{}{}

				select {
				case <-r.Context().Done():
				case <-ctx.Done():
				}
			})

			configDir := t.TempDir()

			p := startWsgetIn(t, configDir, "download", url, "-n", "greet.yaml")
			p.waitUntil(t, "the download stalled", func() bool { return len(stalled) > 0 })
			p.signal(t, syscall.SIGINT)

			res := p.wait(t)

			assertSuccess(t, res, "")
			assert.Empty(t, res.stdout)
			assertNoFiles(t, configDir)
		})
	}
}

func TestConfigDir_ChosenForDownload(t *testing.T) {
	url := serveMacro(t, macroFile(serverDomain, "greet", "send hello"))

	t.Run("WSGET_CONFIG_DIR", func(t *testing.T) {
		envDir := t.TempDir()

		res := runWsgetIn(t, envDir, "download", url, "-n", "greet.yaml")

		assertSuccess(t, res, "")
		assert.FileExists(t, macroPath(envDir, "greet.yaml"))
	})

	t.Run("-c wins over WSGET_CONFIG_DIR", func(t *testing.T) {
		envDir, flagDir := t.TempDir(), t.TempDir()

		res := runWsgetIn(t, envDir, "download", url, "-n", "greet.yaml", "-c", flagDir)

		assertSuccess(t, res, "")
		assert.FileExists(t, macroPath(flagDir, "greet.yaml"))
		assertNoFiles(t, envDir)
	})
}
