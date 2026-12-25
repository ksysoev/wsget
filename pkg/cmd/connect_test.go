package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/core/command"
	"github.com/ksysoev/wsget/pkg/repo/history"
	"github.com/ksysoev/wsget/pkg/ws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createEchoWSHandler() http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() {
			_ = c.Close(websocket.StatusNormalClosure, "")
		}()

		for {
			_, wsr, err := c.Reader(r.Context())
			if err != nil {
				if err == io.EOF {
					return
				}

				return
			}

			wsw, err := c.Writer(r.Context(), websocket.MessageText)
			if err != nil {
				return
			}

			if _, err := io.Copy(wsw, wsr); err != nil {
				return
			}

			if err := wsw.Close(); err != nil {
				return
			}
		}
	})
}

func TestCreateCommands(t *testing.T) {
	tmpDir := os.TempDir()

	tests := []struct {
		name         string
		args         *flags
		expected     []core.Executer
		inputEnabled bool
	}{
		{
			name: "Request with waitResponse",
			args: &flags{
				request:      "test request",
				waitResponse: 5,
			},
			expected: []core.Executer{
				command.NewSend("test request"),
				command.NewWaitForResp(5 * time.Second),
				command.NewExit(),
			},
		},
		{
			name: "Request without waitResponse",
			args: &flags{
				request:      "test request",
				waitResponse: -1,
			},
			expected: []core.Executer{
				command.NewSend("test request"),
			},
		},
		{
			name: "InputFile",
			args: &flags{
				inputFile: tmpDir + "/testfile.txt",
			},
			expected: []core.Executer{
				command.NewInputFileCommand(tmpDir + "/testfile.txt"),
			},
		},
		{
			name:         "Default Edit",
			args:         &flags{},
			inputEnabled: true,
			expected: []core.Executer{
				command.NewEdit(""),
			},
		},
		{
			name:     "Default with input disabled",
			args:     &flags{},
			expected: nil,
		},
		{
			name: "Request with waitResponse and input enabled",
			args: &flags{
				request:      "test request",
				waitResponse: 5,
			},
			inputEnabled: true,
			expected: []core.Executer{
				command.NewSend("test request"),
				command.NewWaitForResp(5 * time.Second),
				command.NewExit(),
			},
		},
		{
			name: "Request without waitResponse and input enabled",
			args: &flags{
				request:      "test request",
				waitResponse: -1,
			},
			inputEnabled: true,
			expected: []core.Executer{
				command.NewSend("test request"),
			},
		},
		{
			name: "InputFile with input enabled",
			args: &flags{
				inputFile: tmpDir + "/testfile.txt",
			},
			inputEnabled: true,
			expected: []core.Executer{
				command.NewInputFileCommand(tmpDir + "/testfile.txt"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := createCommands(tt.args, tt.inputEnabled)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestInitRunOptions(t *testing.T) {
	tmpDir := os.TempDir()

	tests := []struct {
		args         *flags
		expected     *core.RunOptions
		name         string
		expectError  bool
		inputEnabled bool
	}{
		{
			name: "OutputFile and Request",
			args: &flags{
				outputFile:   tmpDir + "/test_output.txt",
				request:      "test request",
				waitResponse: -1,
			},
			expected: &core.RunOptions{
				OutputFile: func() *os.File {
					f, _ := os.Create(tmpDir + "/test_output.txt")
					return f
				}(),
				Commands: []core.Executer{
					command.NewSend("test request"),
				},
			},
			expectError: false,
		},
		{
			name: "Invalid OutputFile",
			args: &flags{
				outputFile: "/invalid/path/test_output.txt",
			},
			expected:    nil,
			expectError: true,
		},
		{
			name: "Request with waitResponse",
			args: &flags{
				request:      "test request",
				waitResponse: 5,
			},
			expected: &core.RunOptions{
				Commands: []core.Executer{
					command.NewSend("test request"),
					command.NewWaitForResp(5 * time.Second),
					command.NewExit(),
				},
			},
			expectError: false,
		},
		{
			name: "InputFile",
			args: &flags{
				inputFile: tmpDir + "/testfile.txt",
			},
			expected: &core.RunOptions{
				Commands: []core.Executer{
					command.NewInputFileCommand(tmpDir + "/testfile.txt"),
				},
			},
			expectError: false,
		},
		{
			name:         "Default Edit",
			args:         &flags{},
			inputEnabled: true,
			expected: &core.RunOptions{
				Commands: []core.Executer{
					command.NewEdit(""),
				},
			},
			expectError: false,
		},
		{
			name:        "Default with input disabled",
			args:        &flags{},
			expected:    &core.RunOptions{},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts, err := initRunOptions(tt.args, tt.inputEnabled, false)
			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expected.Commands, opts.Commands)

				if tt.expected.OutputFile != nil {
					assert.NotNil(t, opts.OutputFile)
				}
			}
		})
	}
}

func TestValidateArgs(t *testing.T) {
	tests := []struct {
		name        string
		wsURL       string
		args        *flags
		expectedErr string
	}{
		{
			name:        "Empty URL",
			wsURL:       "",
			args:        &flags{},
			expectedErr: "url is required",
		},
		{
			name:  "WaitResponse without Request",
			wsURL: "ws://example.com",
			args: &flags{
				waitResponse: 5,
				request:      "",
			},
			expectedErr: "single response timeout could be used only with request",
		},
		{
			name:  "Valid Arguments",
			wsURL: "ws://example.com",
			args: &flags{
				waitResponse: 5,
				request:      "test request",
			},
			expectedErr: "",
		},
		{
			name:  "Valid Arguments without WaitResponse",
			wsURL: "ws://example.com",
			args: &flags{
				waitResponse: -1,
				request:      "test request",
			},
			expectedErr: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateArgs(tt.wsURL, tt.args)
			if tt.expectedErr != "" {
				assert.EqualError(t, err, tt.expectedErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestCreateConnectRunner(t *testing.T) {
	args := &flags{
		request:      "test",
		waitResponse: -1,
	}
	runner := createConnectRunner(args)
	assert.NotNil(t, runner)
}

func TestRunConnectCmd_InvalidHeaders(t *testing.T) {
	ctx := context.Background()
	args := &flags{
		headers:      []string{"InvalidHeader"},
		request:      "test",
		waitResponse: 0,
	}
	err := runConnectCmd(ctx, args, []string{"ws://localhost:8080"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unable to connect to the server")
}
func TestRunConnectCmd_FailToConnect(t *testing.T) {
	ctx := context.Background()
	err := runConnectCmd(ctx, &flags{}, []string{"ws://localhost:0"})
	assert.Error(t, err)
}

func TestRunConnectCmd_NoURL(t *testing.T) {
	ctx := context.Background()
	args := &flags{
		request: "test request",
	}
	err := runConnectCmd(ctx, args, []string{""})
	assert.Error(t, err)
}

func TestInitRunOptions_Interactive(t *testing.T) {
	opts, err := initRunOptions(&flags{}, true, true)
	assert.NoError(t, err)
	assert.True(t, opts.Interactive)

	opts, err = initRunOptions(&flags{}, false, false)
	assert.NoError(t, err)
	assert.False(t, opts.Interactive)
}

func TestRunConnectCmd_NoInputFlag(t *testing.T) {
	server := httptest.NewServer(createEchoWSHandler())
	defer server.Close()

	tmpConfigDir := t.TempDir()

	url := "ws://" + server.Listener.Addr().String()

	ctx := context.Background()
	args := &flags{
		request:      "test request",
		waitResponse: 1,
		noInput:      true,
		configDir:    tmpConfigDir,
	}

	err := runConnectCmd(ctx, args, []string{url})
	assert.NoError(t, err)
}

// createPushWSHandler returns a handler that sends the given messages to the client
// and then closes the connection.
func createPushWSHandler(messages ...string) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		for _, msg := range messages {
			if err := c.Write(r.Context(), websocket.MessageText, []byte(msg)); err != nil {
				return
			}
		}

		_ = c.Close(websocket.StatusNormalClosure, "")
	})
}

func TestRunConnectCmd_ListenOnlyWhenInputDisabled(t *testing.T) {
	tests := []struct {
		name    string
		noInput bool
	}{
		{name: "no-input flag", noInput: true},
		// Under go test stdin is not a terminal, so input is off without the flag too.
		{name: "stdin is not a terminal", noInput: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(createPushWSHandler("first message", "second message"))
			defer server.Close()

			args := &flags{
				waitResponse: -1,
				noInput:      tt.noInput,
				configDir:    t.TempDir(),
			}

			var err error

			stdout, _ := captureOutput(t, func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				err = runConnectCmd(ctx, args, []string{"ws://" + server.Listener.Addr().String()})
			})

			assert.NoError(t, err)

			first := strings.Index(stdout, "first message")
			second := strings.Index(stdout, "second message")

			assert.GreaterOrEqual(t, first, 0, "first message is not printed: %q", stdout)
			assert.Greater(t, second, first, "second message is not printed after the first: %q", stdout)
			assert.NotContains(t, stdout, "->", "request prompt must not be written")
			assert.NotContains(t, stdout, "\x1b[", "no escape sequence must be written")
		})
	}
}

// createNotifyWSHandler returns a handler that closes started once the first client
// message arrives and then keeps reading until the connection ends.
func createNotifyWSHandler(started chan<- struct{}) http.HandlerFunc {
	var once sync.Once

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() { _ = c.CloseNow() }()

		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				return
			}

			once.Do(func() { close(started) })
		}
	})
}

func TestRunConnectCmd_CancelledDuringSleep(t *testing.T) {
	tests := []struct {
		name   string
		macro  string
		script string
	}{
		{
			name:   "sleep in input file",
			script: "- send started\n- sleep 60\n",
		},
		{
			name:   "repeated sleep in input file",
			script: "- send started\n- repeat 3 sleep 60\n",
		},
		{
			name:   "sleep in macro",
			macro:  "version: \"1\"\ndomains:\n    - 127.0.0.1\nmacro:\n    nap:\n        - send started\n        - sleep 60\n",
			script: "- nap\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started := make(chan struct{})

			server := httptest.NewServer(createNotifyWSHandler(started))
			defer server.Close()

			configDir := t.TempDir()

			if tt.macro != "" {
				require.NoError(t, os.Mkdir(filepath.Join(configDir, macroDir), configDirMode))
				require.NoError(t, os.WriteFile(filepath.Join(configDir, macroDir, "nap.yaml"), []byte(tt.macro), 0o600))
			}

			scriptPath := filepath.Join(t.TempDir(), "script.yaml")
			require.NoError(t, os.WriteFile(scriptPath, []byte(tt.script), 0o600))

			args := &flags{
				waitResponse: -1,
				noInput:      true,
				inputFile:    scriptPath,
				configDir:    configDir,
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			wasStarted := make(chan bool, 1)

			// The session is cancelled once the script has reached its sleep: the request
			// sent just before it has arrived, and the sleep gets a moment to begin.
			go func() {
				select {
				case <-started:
					time.Sleep(50 * time.Millisecond)

					wasStarted <- true
				case <-time.After(10 * time.Second):
					wasStarted <- false
				}

				cancel()
			}()

			var (
				err     error
				elapsed time.Duration
			)

			stdout, _ := captureOutput(t, func() {
				start := time.Now()
				err = runConnectCmd(ctx, args, []string{"ws://" + server.Listener.Addr().String()})
				elapsed = time.Since(start)
			})

			assert.NoError(t, err)
			assert.True(t, <-wasStarted, "the script must reach the sleep before the session is cancelled")
			assert.Less(t, elapsed, 5*time.Second, "sleep must stop on cancellation")
			assert.NotContains(t, stdout, "Error:", "an interrupted sleep is not an error")
		})
	}
}

func TestRunConnectCmd_CancelledWhileIdle(t *testing.T) {
	accepted := make(chan struct{})

	var once sync.Once

	// The server keeps the connection open and sends nothing, so the session stays idle.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() { _ = c.CloseNow() }()

		once.Do(func() { close(accepted) })

		_, _, _ = c.Read(r.Context())
	}))
	defer server.Close()

	args := &flags{
		waitResponse: -1,
		noInput:      true,
		configDir:    t.TempDir(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wasAccepted := make(chan bool, 1)

	// The session is cancelled once it is connected and has had a moment to reach the run loop.
	go func() {
		select {
		case <-accepted:
			time.Sleep(100 * time.Millisecond)

			wasAccepted <- true
		case <-time.After(10 * time.Second):
			wasAccepted <- false
		}

		cancel()
	}()

	var err error

	stdout, _ := captureOutput(t, func() {
		err = runConnectCmd(ctx, args, []string{"ws://" + server.Listener.Addr().String()})
	})

	assert.NoError(t, err)
	assert.True(t, <-wasAccepted, "the session must connect before it is cancelled")
	assert.NotContains(t, stdout, "Error:", "a session that ends without an error must not report one")
}

func TestReportRunError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "no error", err: nil, want: ""},
		{name: "cancelled", err: context.Canceled, want: ""},
		{name: "wrapped cancelled", err: fmt.Errorf("CLI run failed: %w", context.Canceled), want: ""},
		{name: "interrupted", err: fmt.Errorf("CLI run failed: %w", core.ErrInterrupted), want: ""},
		{name: "failure", err: errors.New("websocket connection failed"), want: "Error: websocket connection failed\n"},
		{
			name: "normal close by the server",
			err:  fmt.Errorf("websocket connection failed: %w", ws.ErrNormalClosure),
			want: "Connection closed by the server\n",
		},
		{
			name: "dropped connection",
			err:  fmt.Errorf("websocket connection failed: %w", ws.ErrConnectionClosed),
			want: "Error: websocket connection failed: connection closed\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer

			reportRunError(&stderr, tt.err)

			assert.Equal(t, tt.want, stderr.String())
		})
	}
}

func TestSessionError(t *testing.T) {
	normalClose := fmt.Errorf("websocket connection failed: %w", ws.ErrNormalClosure)
	dropped := fmt.Errorf("websocket connection failed: %w", ws.ErrConnectionClosed)
	cmdFailed := fmt.Errorf("CLI run failed: failed to send ping: %w", ws.ErrConnectionClosed)

	tests := []struct {
		runErr  error
		connErr error
		want    error
		name    string
	}{
		{name: "no errors", runErr: nil, connErr: nil, want: nil},
		{name: "normal close reported first", runErr: normalClose, connErr: normalClose, want: normalClose},
		{name: "command fails before the normal close is reported", runErr: cmdFailed, connErr: normalClose, want: normalClose},
		{name: "command fails on a dropped connection", runErr: cmdFailed, connErr: dropped, want: cmdFailed},
		{name: "command fails while connected", runErr: cmdFailed, connErr: nil, want: cmdFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionError(tt.runErr, tt.connErr))
		})
	}
}

func TestRunConnectCmd_ServerClosesNormally(t *testing.T) {
	server := httptest.NewServer(createPushWSHandler("only message"))
	defer server.Close()

	args := &flags{
		waitResponse: -1,
		noInput:      true,
		configDir:    t.TempDir(),
	}

	var err error

	stdout, stderr := captureOutput(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		err = runConnectCmd(ctx, args, []string{"ws://" + server.Listener.Addr().String()})
	})

	assert.NoError(t, err)
	assert.Contains(t, stdout, "only message")
	assert.NotContains(t, stdout, "Error:", "a normal close must not be reported as an error")
	assert.NotContains(t, stdout, "closed", "the close notice must not be written to stdout")
	assert.Equal(t, "Connection closed by the server\n", stderr)
}

func TestRunConnectCmd_ServerClosesAbnormally(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		_ = c.Close(websocket.StatusInternalError, "boom")
	}))
	defer server.Close()

	args := &flags{
		waitResponse: -1,
		noInput:      true,
		configDir:    t.TempDir(),
	}

	var err error

	stdout, stderr := captureOutput(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		err = runConnectCmd(ctx, args, []string{"ws://" + server.Listener.Addr().String()})
	})

	assert.NoError(t, err)
	assert.NotContains(t, stdout, "Error:", "errors must not be written to stdout")
	assert.True(t, strings.HasPrefix(stderr, "Error: websocket connection failed:"), "stderr: %q", stderr)
	assert.Contains(t, stderr, "boom")
	assert.NotContains(t, stderr, "Connection closed by the server")
}

func TestRunConnectCmd_SuccessConnect(t *testing.T) {
	server := httptest.NewServer(createEchoWSHandler())
	defer server.Close()

	tmpConfigDir := t.TempDir()

	url := "ws://" + server.Listener.Addr().String()

	ctx := context.Background()
	args := &flags{
		request:      "test request",
		waitResponse: 1,
		configDir:    tmpConfigDir,
	}

	err := runConnectCmd(ctx, args, []string{url})
	assert.NoError(t, err)
}

func TestSaveHistory(t *testing.T) {
	t.Run("Saved", func(t *testing.T) {
		fileName := filepath.Join(t.TempDir(), "history")

		h := history.NewHistory(fileName)
		h.AddRequest("request1")

		var stderr bytes.Buffer

		saveHistory(&stderr, h)

		assert.Empty(t, stderr.String())

		content, err := os.ReadFile(fileName)
		assert.NoError(t, err)
		assert.Equal(t, "#wsget-history:v2\nrequest1\n", string(content))
	})

	t.Run("FailedSave", func(t *testing.T) {
		// A directory cannot be opened for writing, so the save fails for any user.
		fileName := filepath.Join(t.TempDir(), "history_dir")
		assert.NoError(t, os.Mkdir(fileName, 0o755))

		h := history.NewHistory(fileName)
		h.AddRequest("request1")

		var stderr bytes.Buffer

		saveHistory(&stderr, h)

		out := stderr.String()
		assert.True(t, strings.HasPrefix(out, "Warning: "), "unexpected warning: %q", out)
		assert.Contains(t, out, "history_dir")
		assert.Equal(t, 1, strings.Count(out, "\n"), "expected exactly one warning line")
		assert.True(t, strings.HasSuffix(out, "\n"))
	})
}

// captureOutput runs fn with os.Stdout and os.Stderr redirected to files and returns what fn wrote to each.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()

	dir := t.TempDir()

	outFile, err := os.Create(filepath.Join(dir, "stdout"))
	assert.NoError(t, err)

	errFile, err := os.Create(filepath.Join(dir, "stderr"))
	assert.NoError(t, err)

	origStdout, origStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile

	defer func() {
		os.Stdout, os.Stderr = origStdout, origStderr
	}()

	fn()

	assert.NoError(t, outFile.Close())
	assert.NoError(t, errFile.Close())

	outBytes, err := os.ReadFile(outFile.Name())
	assert.NoError(t, err)

	errBytes, err := os.ReadFile(errFile.Name())
	assert.NoError(t, err)

	return string(outBytes), string(errBytes)
}

func TestRunConnectCmd_FailedHistorySave(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("file permissions do not stop root from writing")
	}

	server := httptest.NewServer(createEchoWSHandler())
	defer server.Close()

	url := "ws://" + server.Listener.Addr().String()

	run := func(configDir string) (stdout, stderr string) {
		args := &flags{
			request:      "test request",
			waitResponse: 1,
			noInput:      true,
			configDir:    configDir,
		}

		return captureOutput(t, func() {
			assert.NoError(t, runConnectCmd(context.Background(), args, []string{url}))
		})
	}

	wantStdout, stderr := run(t.TempDir())
	assert.Empty(t, stderr)

	// Read-only history files load fine and fail to save.
	configDir := t.TempDir()
	for _, name := range []string{historyFilename, historyCmdFilename, historyBinaryFilename} {
		assert.NoError(t, os.WriteFile(filepath.Join(configDir, name), nil, 0o400))
	}

	stdout, stderr := run(configDir)

	assert.Equal(t, wantStdout, stdout)

	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	assert.Len(t, lines, 3)

	for _, line := range lines {
		assert.True(t, strings.HasPrefix(line, "Warning: "), "unexpected warning: %q", line)
	}

	for _, name := range []string{historyFilename, historyCmdFilename, historyBinaryFilename} {
		assert.Contains(t, stderr, filepath.Join(configDir, name)+`"`)
	}
}

func TestRunConnectCmd_ConfigPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not control access on Windows")
	}

	server := httptest.NewServer(createEchoWSHandler())
	defer server.Close()

	url := "ws://" + server.Listener.Addr().String()
	historyFiles := []string{historyFilename, historyCmdFilename, historyBinaryFilename}

	run := func(t *testing.T, configDir string) {
		t.Helper()

		args := &flags{
			request:      "test request",
			waitResponse: 1,
			noInput:      true,
			configDir:    configDir,
		}

		_, stderr := captureOutput(t, func() {
			assert.NoError(t, runConnectCmd(context.Background(), args, []string{url}))
		})

		assert.Empty(t, stderr)
	}

	assertMode := func(t *testing.T, path string, want os.FileMode) {
		t.Helper()

		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), path)
	}

	t.Run("new directory and files are owner only", func(t *testing.T) {
		configDir := filepath.Join(t.TempDir(), "config")

		run(t, configDir)

		assertMode(t, configDir, 0o700)
		assertMode(t, filepath.Join(configDir, macroDir), 0o700)

		for _, name := range historyFiles {
			assertMode(t, filepath.Join(configDir, name), 0o600)
		}
	})

	t.Run("existing directory keeps its mode and existing files are restricted", func(t *testing.T) {
		configDir := filepath.Join(t.TempDir(), "config")

		require.NoError(t, os.Mkdir(configDir, 0o700))
		// Chmod sets the mode exactly, whatever the umask is.
		require.NoError(t, os.Chmod(configDir, 0o755))

		for _, name := range historyFiles {
			path := filepath.Join(configDir, name)

			require.NoError(t, os.WriteFile(path, []byte("old request\n"), 0o600))
			require.NoError(t, os.Chmod(path, 0o644))
		}

		run(t, configDir)

		assertMode(t, configDir, 0o755)
		assertMode(t, filepath.Join(configDir, macroDir), 0o700)

		for _, name := range historyFiles {
			assertMode(t, filepath.Join(configDir, name), 0o600)
		}

		saved, err := os.ReadFile(filepath.Join(configDir, historyFilename))
		require.NoError(t, err)
		assert.Contains(t, string(saved), "old request\n")
	})
}
