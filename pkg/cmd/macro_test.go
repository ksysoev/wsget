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
	"testing"
	"time"

	"github.com/ksysoev/wsget/pkg/repo/macro"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunMacroDownloadCommand_NoUrl(t *testing.T) {
	args := &flags{}
	name := "test"
	unnamedArgs := []string{""}

	err := runMacroDownloadCommand(context.Background(), args, &name, unnamedArgs)
	assert.ErrorContains(t, err, "macro URL is required")
}

func TestRunMacroDownloadCommand_NoConfigDir(t *testing.T) {
	args := &flags{}
	name := "test"
	unnamedArgs := []string{"http://localhost:9999"}

	err := runMacroDownloadCommand(context.Background(), args, &name, unnamedArgs)
	assert.ErrorContains(t, err, "connect: connection refused")
}

func TestRunMacroDownloadCommand_FailToDownload(t *testing.T) {
	args := &flags{configDir: "testdata"}
	name := "test"
	unnamedArgs := []string{"http://localhost:9999"}

	err := runMacroDownloadCommand(context.Background(), args, &name, unnamedArgs)
	assert.ErrorContains(t, err, "connect: connection refused")
}

func TestRunMacroDownloadCommand(t *testing.T) {
	// Act
	runner := createMacroDownloadRunner(&flags{}, nil)
	err := runner(&cobra.Command{}, []string{""})

	// Assert
	assert.ErrorContains(t, err, "macro URL is required")
}

func TestRunMacroDownloadCommand_Success(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	configDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(configDir, macroDir), 0o700))

	name := "test.yaml"

	err := runMacroDownloadCommand(context.Background(), &flags{configDir: configDir}, &name, []string{httpServ.URL})
	require.NoError(t, err)

	saved, err := os.ReadFile(filepath.Join(configDir, macroDir, name))
	require.NoError(t, err)
	assert.Contains(t, string(saved), "example.com")
}

func TestRunMacroDownloadCommand_EmptyConfigDir(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	configDir := t.TempDir()
	name := "test.yaml"

	err := runMacroDownloadCommand(context.Background(), &flags{configDir: configDir}, &name, []string{httpServ.URL})
	require.NoError(t, err)

	// The reference directory gets the same umask applied as the one the command creates.
	reference := filepath.Join(t.TempDir(), "reference")
	require.NoError(t, os.Mkdir(reference, configDirMode))

	want, err := os.Stat(reference)
	require.NoError(t, err)

	info, err := os.Stat(filepath.Join(configDir, macroDir))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, want.Mode().Perm(), info.Mode().Perm())

	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}

	saved, err := os.ReadFile(filepath.Join(configDir, macroDir, name))
	require.NoError(t, err)
	assert.Contains(t, string(saved), "example.com")
}

func TestRunMacroDownloadCommand_Interrupted(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	httpServ := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)

		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))

	t.Cleanup(func() {
		close(release)
		httpServ.Close()
	})

	configDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(configDir, macroDir), 0o700))

	name := "test.yaml"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- runMacroDownloadCommand(ctx, &flags{configDir: configDir}, &name, []string{httpServ.URL})
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the request did not reach the server")
	}

	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "download did not stop after the context was cancelled")
	}

	assert.NoFileExists(t, filepath.Join(configDir, macroDir, name))
}

func TestMacroDownload_FileName(t *testing.T) {
	const validConfig = "version: 1\ndomains: [\"example.com\"]\nmacro:\n  test: [\"exit\"]\n"

	httpServ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, validConfig)
	}))
	t.Cleanup(httpServ.Close)

	tests := []struct {
		name string
		want string
		args []string
	}{
		{name: "no name", want: "default.yaml"},
		{name: "no extension", args: []string{"-n", "mymacros"}, want: "mymacros.yaml"},
		{name: "yaml extension", args: []string{"-n", "mymacros.yaml"}, want: "mymacros.yaml"},
		{name: "yml extension", args: []string{"-n", "mymacros.yml"}, want: "mymacros.yml"},
		{name: "other extension", args: []string{"-n", "mymacros.v1"}, want: "mymacros.v1.yaml"},
		{name: "extension without a dot", args: []string{"-n", "myyaml"}, want: "myyaml.yaml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()

			cmd := initMacroDownloadCommand(&flags{configDir: configDir})
			cmd.SetArgs(append([]string{httpServ.URL}, tt.args...))
			require.NoError(t, cmd.Execute())

			entries, err := os.ReadDir(filepath.Join(configDir, macroDir))
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, tt.want, entries[0].Name())
		})
	}
}

func TestRunMacroDownloadCommand_InvalidName(t *testing.T) {
	for _, name := range []string{"", ".", "..", "sub/..", "/"} {
		t.Run(name, func(t *testing.T) {
			configDir := t.TempDir()

			err := runMacroDownloadCommand(context.Background(), &flags{configDir: configDir}, &name, []string{"http://localhost:9999"})
			assert.EqualError(t, err, "macro file name is required")
			assert.NoDirExists(t, filepath.Join(configDir, macroDir))
		})
	}
}

func TestDownloadResult(t *testing.T) {
	errDownload := errors.New("fail to download macro")
	errNotPrivate := fmt.Errorf("%w: %w", macro.ErrNotPrivate, os.ErrPermission)

	tests := []struct {
		err      error
		expected error
		name     string
		stderr   string
	}{
		{name: "success"},
		{name: "interrupted", err: fmt.Errorf("fail to download macro: %w", context.Canceled)},
		{name: "failure", err: errDownload, expected: errDownload},
		{name: "saved but not private", err: errNotPrivate, stderr: "Warning: " + errNotPrivate.Error() + "\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer

			assert.Equal(t, tt.expected, downloadResult(&stderr, tt.err))
			assert.Equal(t, tt.stderr, stderr.String())
		})
	}
}
