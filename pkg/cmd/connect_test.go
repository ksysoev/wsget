package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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
				command.NewSequence([]core.Executer{
					command.NewSend("test request"),
					command.NewWaitForResp(5 * time.Second),
					command.NewExit(),
				}),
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
				command.NewSequence([]core.Executer{
					command.NewSend("test request"),
					command.NewWaitForResp(5 * time.Second),
					command.NewExit(),
				}),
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
					command.NewSequence([]core.Executer{
						command.NewSend("test request"),
						command.NewWaitForResp(5 * time.Second),
						command.NewExit(),
					}),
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
			opts, outputFile, err := initRunOptions(tt.args, tt.inputEnabled, false)
			if outputFile != nil {
				defer func() { _ = outputFile.Close() }()
			}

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

// closedPortURL returns a ws:// URL of a local port that nothing listens on.
func closedPortURL(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := listener.Addr().String()

	require.NoError(t, listener.Close())

	return "ws://" + addr
}

func TestRunConnectCmd_FailToConnect(t *testing.T) {
	args := &flags{
		waitResponse: -1,
		noInput:      true,
		configDir:    t.TempDir(),
	}

	wsURL := closedPortURL(t)

	var err error

	stdout, stderr := captureOutput(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		err = runConnectCmd(ctx, args, []string{wsURL})
	})

	require.Error(t, err)
	assert.ErrorAs(t, err, &reportedError{}, "a failed session is returned as already reported")
	assert.NotContains(t, stdout, "Error:", "errors must not be written to stdout")
	assert.True(t, strings.HasPrefix(stderr, "Error: websocket connection failed:"), "stderr: %q", stderr)
	assert.Equal(t, 1, strings.Count(stderr, "\n"), "exactly one line is expected: %q", stderr)
}

func TestConnectCommand_FailedSessionIsReportedOnce(t *testing.T) {
	wsURL := closedPortURL(t)

	cmd := InitCommands("test")

	var cmdOut, cmdErr bytes.Buffer

	cmd.SetOut(&cmdOut)
	cmd.SetErr(&cmdErr)
	cmd.SetArgs([]string{wsURL, "--no-input", "--config-dir", t.TempDir()})

	var err error

	stdout, stderr := captureOutput(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		err = cmd.ExecuteContext(ctx)
	})

	require.Error(t, err, "a failed session must give a non-zero exit code")

	all := stdout + stderr + cmdOut.String() + cmdErr.String()

	assert.True(t, strings.HasPrefix(stderr, "Error: websocket connection failed:"), "stderr: %q", stderr)
	assert.Equal(t, 1, strings.Count(all, "Error:"), "the error must be printed exactly once: %q", all)
	assert.NotContains(t, all, "Usage:", "a failed session must not print the usage text")
}

func TestConnectCommand_FlagErrorPrintsUsage(t *testing.T) {
	cmd := InitCommands("test")

	var cmdOut, cmdErr bytes.Buffer

	cmd.SetOut(&cmdOut)
	cmd.SetErr(&cmdErr)
	cmd.SetArgs([]string{"ws://127.0.0.1:1", "--no-such-flag"})

	var err error

	stdout, stderr := captureOutput(t, func() {
		err = cmd.ExecuteContext(context.Background())
	})

	require.Error(t, err)

	all := stdout + stderr + cmdOut.String() + cmdErr.String()

	assert.Equal(t, 1, strings.Count(all, "Error:"), "the error must be printed exactly once: %q", all)
	assert.Contains(t, all, "unknown flag: --no-such-flag")
	assert.Contains(t, all, "Usage:", "an error in the flags still prints the usage text")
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
	opts, _, err := initRunOptions(&flags{}, true, true)
	assert.NoError(t, err)
	assert.True(t, opts.Interactive)

	opts, _, err = initRunOptions(&flags{}, false, false)
	assert.NoError(t, err)
	assert.False(t, opts.Interactive)
}

func TestRunConnectCmd_OutputFile(t *testing.T) {
	const previous = "a capture of an earlier run that is longer than the new one\n"

	echo := httptest.NewServer(createEchoWSHandler())
	defer echo.Close()

	silent := httptest.NewServer(createPushWSHandler())
	defer silent.Close()

	// refusing answers the handshake with an ordinary HTTP response, so the connection is never established.
	refusing := httptest.NewServer(http.NotFoundHandler())
	defer refusing.Close()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		ctx      context.Context
		name     string
		url      string
		request  string
		expected string
		wait     int
		wantErr  bool
	}{
		{
			name:     "server is down",
			ctx:      context.Background(),
			url:      closedPortURL(t),
			wait:     -1,
			expected: previous,
			wantErr:  true,
		},
		{
			name:     "handshake is refused",
			ctx:      context.Background(),
			url:      "ws://" + refusing.Listener.Addr().String(),
			wait:     -1,
			expected: previous,
			wantErr:  true,
		},
		{
			name:     "cancelled before the connection is established",
			ctx:      cancelled,
			url:      "ws://" + echo.Listener.Addr().String(),
			wait:     -1,
			expected: previous,
		},
		{
			name:     "session overwrites the file",
			ctx:      context.Background(),
			url:      "ws://" + echo.Listener.Addr().String(),
			request:  "ping",
			wait:     5,
			expected: "ping\n\nping\n\n",
		},
		{
			name:     "session without messages empties the file",
			ctx:      context.Background(),
			url:      "ws://" + silent.Listener.Addr().String(),
			wait:     -1,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputFile := filepath.Join(t.TempDir(), "output.txt")
			require.NoError(t, os.WriteFile(outputFile, []byte(previous), 0o600))

			args := &flags{
				request:      tt.request,
				waitResponse: tt.wait,
				noInput:      true,
				outputFile:   outputFile,
				configDir:    t.TempDir(),
			}

			var err error

			captureOutput(t, func() {
				ctx, cancel := context.WithTimeout(tt.ctx, 10*time.Second)
				defer cancel()

				err = runConnectCmd(ctx, args, []string{tt.url})
			})

			assert.Equal(t, tt.wantErr, err != nil, "error: %v", err)

			content, err := os.ReadFile(outputFile)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, string(content))
		})
	}
}

func TestOpenOutputFile_Permissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits that refuse reading")
	}

	if os.Geteuid() == 0 {
		t.Skip("root may read and write every file")
	}

	const previous = "old capture"

	tests := []struct {
		name     string
		expected string
		mode     os.FileMode
		wantErr  bool
	}{
		{name: "read and write", mode: 0o600, expected: "new capture"},
		{name: "write only", mode: 0o200, expected: "new capture"},
		{name: "read only", mode: 0o400, expected: previous, wantErr: true},
		{name: "no access", mode: 0, expected: previous, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output.txt")
			require.NoError(t, os.WriteFile(path, []byte(previous), 0o600))
			require.NoError(t, os.Chmod(path, tt.mode))

			f, err := openOutputFile(path)

			if tt.wantErr {
				require.ErrorIs(t, err, os.ErrPermission)
			} else {
				require.NoError(t, err)

				info, err := f.Stat()
				require.NoError(t, err)
				assert.Equal(t, int64(len(previous)), info.Size(), "opening must keep the content")

				_, err = f.WriteString("new capture")
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}

			require.NoError(t, os.Chmod(path, 0o600))

			content, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, string(content))
		})
	}
}

func TestSameFileStream(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	symlink := filepath.Join(dir, "symlink")
	hardLink := filepath.Join(dir, "hardlink")

	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })

		return f
	}

	log, log2, other := open(path), open(path), open(filepath.Join(dir, "other"))

	require.NoError(t, os.Symlink(path, symlink))
	require.NoError(t, os.Link(path, hardLink))

	closed := open(path)
	require.NoError(t, closed.Close())

	_, pipe, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pipe.Close() })

	tests := []struct {
		output  *os.File
		want    *os.File
		name    string
		streams []*os.File
	}{
		{name: "stdout", output: open(path), streams: []*os.File{log, other}, want: log},
		{name: "stderr", output: open(path), streams: []*os.File{other, log}, want: log},
		{name: "both", output: open(path), streams: []*os.File{log, log2}, want: log},
		{name: "symbolic link", output: open(symlink), streams: []*os.File{log, other}, want: log},
		{name: "hard link", output: open(hardLink), streams: []*os.File{log, other}, want: log},
		{name: "another file", output: open(path), streams: []*os.File{other, pipe}},
		{name: "same pipe", output: pipe, streams: []*os.File{pipe, pipe}},
		{name: "closed stream", output: open(path), streams: []*os.File{closed, log}, want: log},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sameFileStream(tt.output, tt.streams...)

			require.NoError(t, err)
			assert.Same(t, tt.want, got)
		})
	}

	t.Run("closed output file", func(t *testing.T) {
		_, err := sameFileStream(closed, log)

		assert.ErrorIs(t, err, os.ErrClosed)
	})
}

func TestInitRunOptions_OutputFileIsStdout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")

	log, err := os.Create(path)
	require.NoError(t, err)

	defer func() { _ = log.Close() }()

	stdout := os.Stdout
	os.Stdout = log

	defer func() { os.Stdout = stdout }()

	opts, outputFile, err := initRunOptions(&flags{outputFile: path}, false, false)

	require.NoError(t, err)
	assert.Nil(t, outputFile, "the caller must neither empty nor close stdout")
	assert.Same(t, log, opts.OutputFile)
}

func TestTruncateOutputFile(t *testing.T) {
	t.Run("not a regular file", func(t *testing.T) {
		r, w, err := os.Pipe()
		require.NoError(t, err)

		defer func() { _ = r.Close() }()
		defer func() { _ = w.Close() }()

		assert.NoError(t, truncateOutputFile(w))
	})

	t.Run("closed file", func(t *testing.T) {
		f, err := os.Create(filepath.Join(t.TempDir(), "output.txt"))
		require.NoError(t, err)
		require.NoError(t, f.Close())

		assert.ErrorIs(t, truncateOutputFile(f), os.ErrClosed)
	})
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
		{name: "exit", err: fmt.Errorf("CLI run failed: %w", core.ErrExit), want: ""},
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
		{
			name: "normal close with unfinished commands",
			err:  errUnfinished,
			want: "Error: connection closed by the server before the commands finished\n",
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

func TestSessionResult(t *testing.T) {
	failure := errors.New("websocket connection failed")

	tests := []struct {
		err      error
		name     string
		wantFail bool
	}{
		{name: "no error", err: nil},
		{name: "cancelled", err: fmt.Errorf("CLI run failed: %w", context.Canceled)},
		{name: "interrupted", err: fmt.Errorf("CLI run failed: %w", core.ErrInterrupted)},
		{name: "exit", err: fmt.Errorf("CLI run failed: %w", core.ErrExit)},
		{name: "normal close by the server", err: fmt.Errorf("websocket connection failed: %w", ws.ErrNormalClosure)},
		{name: "failure", err: failure, wantFail: true},
		{
			name:     "dropped connection",
			err:      fmt.Errorf("websocket connection failed: %w", ws.ErrConnectionClosed),
			wantFail: true,
		},
		{name: "normal close with unfinished commands", err: errUnfinished, wantFail: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sessionResult(tt.err)

			if !tt.wantFail {
				assert.NoError(t, got)

				return
			}

			require.Error(t, got)
			assert.ErrorAs(t, got, &reportedError{})
			assert.ErrorIs(t, got, tt.err)
			assert.EqualError(t, got, tt.err.Error())
		})
	}
}

func TestSessionError(t *testing.T) {
	normalClose := fmt.Errorf("websocket connection failed: %w", ws.ErrNormalClosure)
	dropped := fmt.Errorf("websocket connection failed: %w", ws.ErrConnectionClosed)
	abnormal := errors.New("websocket connection failed: connection closed: StatusInternalError boom")
	cmdFailed := fmt.Errorf("failed to send ping: %w", ws.ErrConnectionClosed)
	runCmdFailed := fmt.Errorf("CLI run failed: %w", cmdFailed)
	// The shape core.CLI.Run gives the error of a queued command that did not finish.
	unfinished := fmt.Errorf("%w: %w", core.ErrCommandsUnfinished, cmdFailed)
	runUnfinished := fmt.Errorf("CLI run failed: %w", unfinished)
	runExit := fmt.Errorf("CLI run failed: %w", core.ErrExit)
	notEmptied := errors.New("fail to truncate output file: input/output error")

	tests := []struct {
		want error
		name string
		end  sessionEnd
	}{
		{name: "no errors", end: sessionEnd{}, want: nil},
		{
			name: "completed exit",
			end:  sessionEnd{runErr: runExit, cliErr: core.ErrExit, queued: true},
			want: nil,
		},
		{
			name: "completed exit beats an abnormal close",
			end:  sessionEnd{runErr: abnormal, connErr: abnormal, cliErr: core.ErrExit, queued: true},
			want: nil,
		},
		{
			name: "completed exit beats a normal close",
			end:  sessionEnd{runErr: normalClose, connErr: normalClose, cliErr: core.ErrExit, queued: true},
			want: nil,
		},
		{
			name: "cancelled by the user with commands unfinished",
			end:  sessionEnd{runErr: runUnfinished, cliErr: unfinished, userCancelled: true, queued: true},
			want: nil,
		},
		{
			name: "cancelled by the user beats a normal close with commands unfinished",
			end: sessionEnd{
				runErr: normalClose, connErr: normalClose, cliErr: unfinished, userCancelled: true, queued: true,
			},
			want: nil,
		},
		{
			name: "cancelled by the user beats an abnormal close",
			end:  sessionEnd{runErr: abnormal, connErr: abnormal, userCancelled: true},
			want: nil,
		},
		{
			name: "normal close with nothing queued",
			end:  sessionEnd{runErr: normalClose, connErr: normalClose},
			want: normalClose,
		},
		{
			name: "normal close after the queued commands finished",
			end:  sessionEnd{runErr: normalClose, connErr: normalClose, queued: true},
			want: normalClose,
		},
		{
			name: "normal close cuts off queued commands",
			end:  sessionEnd{runErr: normalClose, connErr: normalClose, cliErr: unfinished, queued: true},
			want: errUnfinished,
		},
		{
			name: "queued command fails before the normal close is reported",
			end:  sessionEnd{runErr: runUnfinished, connErr: normalClose, cliErr: unfinished, queued: true},
			want: errUnfinished,
		},
		{
			name: "normal close before the queued commands started",
			end: sessionEnd{
				runErr: normalClose, connErr: normalClose, cliErr: core.ErrCommandsUnfinished, queued: true,
			},
			want: errUnfinished,
		},
		{
			name: "normal close before a run with nothing queued started",
			end:  sessionEnd{runErr: normalClose, connErr: normalClose, cliErr: core.ErrCommandsUnfinished},
			want: normalClose,
		},
		{
			name: "output file not emptied beats a normal close with nothing queued",
			end: sessionEnd{
				runErr: normalClose, connErr: normalClose, cliErr: core.ErrCommandsUnfinished, outputErr: notEmptied,
			},
			want: notEmptied,
		},
		{
			name: "output file not emptied beats a normal close with commands unfinished",
			end: sessionEnd{
				runErr: notEmptied, connErr: normalClose, cliErr: core.ErrCommandsUnfinished, outputErr: notEmptied, queued: true,
			},
			want: notEmptied,
		},
		{
			name: "typed command fails before the normal close is reported",
			end:  sessionEnd{runErr: runCmdFailed, connErr: normalClose, cliErr: cmdFailed, queued: true},
			want: normalClose,
		},
		{
			name: "command fails on a dropped connection",
			end:  sessionEnd{runErr: runCmdFailed, connErr: dropped, cliErr: cmdFailed},
			want: runCmdFailed,
		},
		{
			name: "queued command fails on a dropped connection",
			end:  sessionEnd{runErr: dropped, connErr: dropped, cliErr: unfinished, queued: true},
			want: dropped,
		},
		{
			name: "queued command fails while connected",
			end:  sessionEnd{runErr: runUnfinished, cliErr: unfinished, queued: true},
			want: runUnfinished,
		},
		{
			name: "abnormal close",
			end:  sessionEnd{runErr: abnormal, connErr: abnormal},
			want: abnormal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sessionError(tt.end))
		})
	}

	assert.NotErrorIs(t, errUnfinished, ws.ErrNormalClosure, "unfinished commands are a failure, not a notice")
}

func TestConnectionError(t *testing.T) {
	cause := fmt.Errorf("websocket connection failed: %w", ws.ErrNormalClosure)
	err := connectionError{err: cause}

	assert.EqualError(t, err, cause.Error())
	assert.ErrorIs(t, err, core.ErrConnectionEnded)
	assert.ErrorIs(t, err, ws.ErrNormalClosure)
	assert.NotErrorIs(t, err, core.ErrInterrupted)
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

	require.Error(t, err, "an abnormal close must give a non-zero exit code")
	assert.ErrorAs(t, err, &reportedError{}, "a failed session is returned as already reported")
	assert.NotContains(t, stdout, "Error:", "errors must not be written to stdout")
	assert.True(t, strings.HasPrefix(stderr, "Error: websocket connection failed:"), "stderr: %q", stderr)
	assert.Equal(t, 1, strings.Count(stderr, "Error:"), "the error must be printed exactly once: %q", stderr)
	assert.Contains(t, stderr, "boom")
	assert.NotContains(t, stderr, "Connection closed by the server")
}

// sessionServer describes what a test server does with a connection it accepted.
type sessionServer struct {
	// push is sent to the client right after the connection is accepted, if not empty.
	push string
	// closeCode is the status the server closes the connection with; it is ignored when drop or hold is set.
	closeCode websocket.StatusCode
	// readFirst makes the server wait for one client message before it goes on.
	readFirst bool
	// reply makes the server answer the first client message; it implies readFirst.
	reply bool
	// drop makes the server cut the connection without a close frame.
	drop bool
	// hold makes the server keep the connection open and silent until the client leaves.
	hold bool
}

// handler returns the HTTP handler that serves a WebSocket connection the way s describes.
func (s sessionServer) handler() http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		defer func() { _ = c.CloseNow() }()

		if s.push != "" {
			if err := c.Write(r.Context(), websocket.MessageText, []byte(s.push)); err != nil {
				return
			}
		}

		if s.readFirst || s.reply {
			if _, _, err := c.Read(r.Context()); err != nil {
				return
			}
		}

		if s.reply {
			if err := c.Write(r.Context(), websocket.MessageText, []byte("the reply")); err != nil {
				return
			}
		}

		switch {
		case s.hold:
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		case s.drop:
			// The deferred CloseNow cuts the connection without a close frame.
		default:
			_ = c.Close(s.closeCode, "")
		}
	})
}

func TestRunConnectCmd_SessionEndings(t *testing.T) {
	const notice = "Connection closed by the server\n"

	tests := []struct {
		wantErr      error
		name         string
		request      string
		script       string
		wantStderr   string
		wantStdout   string
		server       sessionServer
		maxMsgSize   int64
		waitResponse int
		repeat       int
		wantFail     bool
	}{
		{
			name:         "read error: message too big",
			server:       sessionServer{push: strings.Repeat("x", 200), hold: true},
			waitResponse: -1,
			maxMsgSize:   10,
			wantFail:     true,
			wantStderr:   "Error: websocket connection failed:",
		},
		{
			name:         "dropped connection",
			server:       sessionServer{drop: true},
			waitResponse: -1,
			wantFail:     true,
			wantStderr:   "Error: websocket connection failed:",
		},
		{
			name:         "close with status 1011",
			server:       sessionServer{closeCode: websocket.StatusInternalError},
			waitResponse: -1,
			wantFail:     true,
			wantStderr:   "Error: websocket connection failed:",
		},
		{
			name:         "close with status 1001",
			server:       sessionServer{closeCode: websocket.StatusGoingAway},
			waitResponse: -1,
			wantFail:     true,
			wantStderr:   "Error: websocket connection failed:",
		},
		{
			name:         "close with status 1000 and nothing queued",
			server:       sessionServer{push: "only message", closeCode: websocket.StatusNormalClosure},
			waitResponse: -1,
			wantStdout:   "only message",
			wantStderr:   notice,
		},
		{
			name:         "close frame without a status code and nothing queued",
			server:       sessionServer{push: "only message", closeCode: websocket.StatusNoStatusRcvd},
			waitResponse: -1,
			wantStdout:   "only message",
			wantStderr:   notice,
		},
		{
			name:         "script with a command that fails",
			server:       sessionServer{hold: true},
			script:       "- sendbin !!!\n",
			waitResponse: -1,
			wantFail:     true,
			wantErr:      core.ErrCommandsUnfinished,
			wantStderr:   "Error: CLI run failed:",
		},
		{
			name:         "request with no reply before the timeout",
			server:       sessionServer{hold: true},
			request:      "ping",
			waitResponse: 1,
			wantFail:     true,
			wantErr:      context.DeadlineExceeded,
			wantStderr:   "Error: CLI run failed:",
		},
		{
			name:         "request cut off by a normal close before the reply",
			server:       sessionServer{readFirst: true, closeCode: websocket.StatusNormalClosure},
			request:      "ping",
			waitResponse: 5,
			repeat:       5,
			wantFail:     true,
			wantErr:      errUnfinished,
			wantStderr:   "Error: connection closed by the server before the commands finished\n",
		},
		{
			name:         "request cut off by a close frame without a status code",
			server:       sessionServer{readFirst: true, closeCode: websocket.StatusNoStatusRcvd},
			request:      "ping",
			waitResponse: 5,
			repeat:       5,
			wantFail:     true,
			wantErr:      errUnfinished,
			wantStderr:   "Error: connection closed by the server before the commands finished\n",
		},
		{
			name:         "script cut off by a normal close with commands left",
			server:       sessionServer{readFirst: true, closeCode: websocket.StatusNormalClosure},
			script:       "- send ping\n- wait 5\n- exit\n",
			waitResponse: -1,
			repeat:       5,
			wantFail:     true,
			wantErr:      errUnfinished,
			wantStderr:   "Error: connection closed by the server before the commands finished\n",
		},
		{
			name:         "script finished before a normal close",
			server:       sessionServer{reply: true, closeCode: websocket.StatusNormalClosure},
			script:       "- send ping\n- wait 5\n",
			waitResponse: -1,
			repeat:       5,
			wantStdout:   "the reply",
			wantStderr:   notice,
		},
		{
			name:         "request with a reply",
			server:       sessionServer{reply: true, hold: true},
			request:      "ping",
			waitResponse: 5,
			wantStdout:   "the reply",
		},
		{
			name:         "request with a reply and a normal close right after it",
			server:       sessionServer{reply: true, closeCode: websocket.StatusNormalClosure},
			request:      "ping",
			waitResponse: 5,
			repeat:       20,
			wantStdout:   "the reply",
		},
		{
			name:         "request with a reply and an abnormal close right after it",
			server:       sessionServer{reply: true, closeCode: websocket.StatusInternalError},
			request:      "ping",
			waitResponse: 5,
			repeat:       20,
			wantStdout:   "the reply",
		},
		{
			name:         "request with a reply and a dropped connection right after it",
			server:       sessionServer{reply: true, drop: true},
			request:      "ping",
			waitResponse: 5,
			repeat:       20,
			wantStdout:   "the reply",
		},
		{
			name:         "script that ends with exit",
			server:       sessionServer{reply: true, hold: true},
			script:       "- send ping\n- wait 5\n- exit\n",
			waitResponse: -1,
			wantStdout:   "the reply",
		},
		{
			name:         "script that ends with exit and an abnormal close right after the reply",
			server:       sessionServer{reply: true, closeCode: websocket.StatusInternalError},
			script:       "- send ping\n- wait 5\n- exit\n",
			waitResponse: -1,
			repeat:       20,
			wantStdout:   "the reply",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.server.handler())
			defer server.Close()

			wsURL := "ws://" + server.Listener.Addr().String()

			for range max(tt.repeat, 1) {
				args := &flags{
					request:      tt.request,
					waitResponse: tt.waitResponse,
					maxMsgSize:   tt.maxMsgSize,
					noInput:      true,
					configDir:    t.TempDir(),
				}

				if tt.script != "" {
					args.inputFile = filepath.Join(t.TempDir(), "script.yaml")
					require.NoError(t, os.WriteFile(args.inputFile, []byte(tt.script), 0o600))
				}

				var (
					err     error
					elapsed time.Duration
				)

				stdout, stderr := captureOutput(t, func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()

					start := time.Now()
					err = runConnectCmd(ctx, args, []string{wsURL})
					elapsed = time.Since(start)
				})

				// A session that reaches the deadline of the test would end without an error and hide a hang.
				require.Less(t, elapsed, 4*time.Second, "the session must end on its own")
				assert.NotContains(t, stdout, "Error:", "errors must not be written to stdout")
				assert.Contains(t, stdout, tt.wantStdout)

				if !tt.wantFail {
					require.NoError(t, err)
					assert.Equal(t, tt.wantStderr, stderr)

					continue
				}

				require.Error(t, err, "a failed session must give a non-zero exit code")
				assert.ErrorAs(t, err, &reportedError{}, "a failed session is returned as already reported")
				assert.True(t, strings.HasPrefix(stderr, tt.wantStderr), "stderr: %q", stderr)
				assert.Equal(t, 1, strings.Count(stderr, "Error:"), "the error must be printed exactly once: %q", stderr)
				assert.Equal(t, 1, strings.Count(stderr, "\n"), "exactly one line is expected: %q", stderr)
				assert.NotContains(t, stderr, "Connection closed by the server")

				if tt.wantErr != nil {
					assert.ErrorIs(t, err, tt.wantErr)
				}
			}
		})
	}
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

	t.Run("UnreadableFile", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("permission bits do not control access on Windows")
		}

		if os.Geteuid() == 0 {
			t.Skip("file permissions do not stop root from reading")
		}

		const content = "#wsget-history:v2\nold\n"

		fileName := filepath.Join(t.TempDir(), "history")
		require.NoError(t, os.WriteFile(fileName, []byte(content), 0o600))

		h, err := history.LoadFromFile(fileName)
		require.NoError(t, err)

		h.AddRequest("request1")

		// The file can still be written, but it cannot be read again to merge the new request into it.
		require.NoError(t, os.Chmod(fileName, 0o200))

		var stderr bytes.Buffer

		saveHistory(&stderr, h)

		out := stderr.String()
		assert.True(t, strings.HasPrefix(out, "Warning: "), "unexpected warning: %q", out)
		assert.Contains(t, out, fileName)
		assert.Equal(t, 1, strings.Count(out, "\n"), "expected exactly one warning line")
		assert.True(t, strings.HasSuffix(out, "\n"))

		require.NoError(t, os.Chmod(fileName, 0o600))

		saved, err := os.ReadFile(fileName)
		assert.NoError(t, err)
		assert.Equal(t, content, string(saved))
	})
}

func TestSaveHistory_OverlappingSessions(t *testing.T) {
	for _, name := range []string{historyFilename, historyCmdFilename, historyBinaryFilename} {
		t.Run(name, func(t *testing.T) {
			fileName := filepath.Join(t.TempDir(), name)

			sessionA, err := history.LoadFromFile(fileName)
			require.NoError(t, err)

			sessionB, err := history.LoadFromFile(fileName)
			require.NoError(t, err)

			var stderr bytes.Buffer

			sessionA.AddRequest("from A")
			saveHistory(&stderr, sessionA)

			sessionB.AddRequest("from B")
			saveHistory(&stderr, sessionB)

			assert.Empty(t, stderr.String())

			content, err := os.ReadFile(fileName)
			assert.NoError(t, err)
			assert.Equal(t, "#wsget-history:v2\nfrom A\nfrom B\n", string(content))
		})
	}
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

func TestRunConnectCmd_HeadlessRunLeavesHistoryUntouched(t *testing.T) {
	server := httptest.NewServer(createEchoWSHandler())
	defer server.Close()

	url := "ws://" + server.Listener.Addr().String()
	historyFiles := []string{historyFilename, historyCmdFilename, historyBinaryFilename}
	modTime := time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name    string
		request string
		script  string
		// content is what each history file holds before the run.
		content string
	}{
		{
			name:    "request with a wait",
			request: "test request",
			content: "#wsget-history:v2\nold1\nold2\n",
		},
		{
			name:    "request with a wait and old-format files",
			request: "test request",
			content: "old1\nmulti\\nline\nlast without newline",
		},
		{
			name:    "script file",
			script:  "- send ping\n- wait 5\n- exit\n",
			content: "#wsget-history:v2\nold1\nold2\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()

			for _, name := range historyFiles {
				path := filepath.Join(configDir, name)

				require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o600))
				require.NoError(t, os.Chtimes(path, modTime, modTime))
			}

			args := &flags{
				request:      tt.request,
				waitResponse: -1,
				noInput:      true,
				configDir:    configDir,
			}

			if tt.request != "" {
				args.waitResponse = 1
			}

			if tt.script != "" {
				args.inputFile = filepath.Join(t.TempDir(), "script.yaml")
				require.NoError(t, os.WriteFile(args.inputFile, []byte(tt.script), 0o600))
			}

			_, stderr := captureOutput(t, func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				assert.NoError(t, runConnectCmd(ctx, args, []string{url}))
			})

			assert.Empty(t, stderr)

			for _, name := range historyFiles {
				path := filepath.Join(configDir, name)

				content, err := os.ReadFile(path)
				assert.NoError(t, err)
				assert.Equal(t, tt.content, string(content), name)

				info, err := os.Stat(path)
				require.NoError(t, err)
				assert.True(t, info.ModTime().Equal(modTime), "%s was written: modification time is %s", name, info.ModTime())
			}
		})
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
