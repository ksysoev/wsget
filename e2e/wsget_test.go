//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	// runTimeout is the time a wsget process gets to exit before it is killed.
	// It is longer than any wait a test asks wsget for, so only a hanging process reaches it.
	runTimeout = 30 * time.Second
	// raceReport is the line the race detector writes to stderr for every data race.
	raceReport = "WARNING: DATA RACE"
)

// result is what a finished wsget process left behind.
type result struct {
	stdout   string
	stderr   string
	exitCode int
}

// runWsget runs the wsget binary with args and waits for it to exit.
// The process has no terminal and gets an empty config directory of its own, so it never touches ~/.wsget.
// It returns the output and the exit code. A non-zero exit code is not a failure: the caller checks it.
// The test fails, showing the output, if the process does not exit within runTimeout, is ended by a signal
// or reports a data race.
func runWsget(t *testing.T, args ...string) result {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), runTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, wsgetPath, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	cmd.Env = append(os.Environ(),
		"WSGET_CONFIG_DIR="+t.TempDir(),
		// Without this, a binary built with the race detector sleeps for a second when it exits.
		"GORACE=atexit_sleep_ms=0",
		// The caller's environment must not turn colours off: only the missing terminal may.
		"NO_COLOR=",
		"TERM=xterm-256color",
	)

	err := cmd.Run()
	res := result{stdout: stdout.String(), stderr: stderr.String(), exitCode: cmd.ProcessState.ExitCode()}

	if ctx.Err() != nil {
		t.Fatalf("wsget %q did not exit within %s and was killed\n%s", args, runTimeout, res.output())
	}

	// An ExitError with an exit code is a process that ended on its own; the code is -1 after a signal.
	var exitErr *exec.ExitError
	if err != nil && (!errors.As(err, &exitErr) || res.exitCode < 0) {
		t.Fatalf("failed to run wsget %q: %v\n%s", args, err, res.output())
	}

	if strings.Contains(res.stderr, raceReport) {
		t.Fatalf("wsget %q reported a data race\n%s", args, res.output())
	}

	return res
}

// output returns the stdout and stderr of the process, labelled, for a failure message.
func (r result) output() string {
	return "--- stdout ---\n" + r.stdout + "\n--- stderr ---\n" + r.stderr
}
