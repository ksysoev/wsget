//go:build e2e

// Package e2e runs the real wsget binary against local servers and checks what a user would see:
// its output, its exit code and the messages that reach the server.
//
// The tests are behind the e2e build tag. Run them with "make e2e".
//
// To measure how much of wsget the tests run, set GOCOVERDIR to the absolute path of an existing
// directory. The wsget processes then write their coverage there, for "go tool covdata" to read.
// A process that is killed writes none, so tests should let wsget exit by itself.
package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// testVersion is the version built into the binary under test.
const testVersion = "1.2.3-e2e"

// wsgetPath is the path of the binary under test. TestMain sets it before any test runs.
var wsgetPath string

// TestMain builds the binary under test once and runs the tests against it.
func TestMain(m *testing.M) {
	code, err := buildAndRun(m)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		code = 1
	}

	os.Exit(code)
}

// buildAndRun builds wsget into a temporary directory, runs the tests and removes the directory.
// The binary records coverage only if GOCOVERDIR is set: without it, such a binary warns on stderr.
// It returns the exit code of the tests, and an error if the binary cannot be built.
func buildAndRun(m *testing.M) (code int, err error) {
	dir, err := os.MkdirTemp("", "wsget-e2e-")
	if err != nil {
		return 0, fmt.Errorf("failed to create a directory for the wsget binary: %w", err)
	}

	defer func() { _ = os.RemoveAll(dir) }()

	wsgetPath = filepath.Join(dir, "wsget")

	cover := "-cover=false"
	if os.Getenv("GOCOVERDIR") != "" {
		cover = "-cover=true"
	}

	build := exec.Command("go", "build", "-race", cover, "-ldflags", "-X main.version="+testVersion,
		"-o", wsgetPath, "github.com/ksysoev/wsget/cmd/wsget")

	if out, err := build.CombinedOutput(); err != nil {
		return 0, fmt.Errorf("failed to build wsget: %w\n%s", err, out)
	}

	return m.Run(), nil
}
