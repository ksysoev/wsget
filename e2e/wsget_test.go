//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// runTimeout is the time a wsget process gets to exit before it is killed.
	// It is longer than any wait a test asks wsget for, so only a hanging process reaches it.
	runTimeout = 30 * time.Second
	// pollInterval is how often process.waitUntil checks for its event.
	pollInterval = 5 * time.Millisecond
	// raceReport is the line the race detector writes to stderr for every data race.
	raceReport = "WARNING: DATA RACE"
)

// result is what a finished wsget process left behind.
type result struct {
	stdout   string
	stderr   string
	exitCode int
}

// buffer collects the output of a process. It can be read while the process still writes to it.
type buffer struct {
	data bytes.Buffer
	mu   sync.Mutex
}

// Write appends p to the buffer. It never fails.
func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.data.Write(p)
}

// String returns what was written so far.
func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.data.String()
}

// process is a wsget process started by a test.
type process struct {
	// ctx ends when the process runs out of its time limit, which also kills it; cancel ends it early.
	ctx    context.Context
	cancel context.CancelFunc
	cmd    *exec.Cmd
	// done is closed when the process has exited; err is what waiting for it returned.
	done   chan struct{}
	err    error
	stdout buffer
	stderr buffer
}

// runWsget runs the wsget binary with args and waits for it to exit.
// See startWsget for the environment of the process, and process.wait for the result and for what fails the test.
func runWsget(t *testing.T, args ...string) result {
	t.Helper()

	return startWsget(t, args...).wait(t)
}

// runWsgetIn is runWsget with configDir as the config directory.
func runWsgetIn(t *testing.T, configDir string, args ...string) result {
	t.Helper()

	return startWsgetIn(t, configDir, args...).wait(t)
}

// startWsget starts the wsget binary with args and returns without waiting for it to exit.
// The process has no terminal and gets an empty config directory of its own, so it never touches ~/.wsget.
// It is killed after runTimeout, or when the test ends.
func startWsget(t *testing.T, args ...string) *process {
	t.Helper()

	return startWsgetIn(t, t.TempDir(), args...)
}

// startWsgetIn is startWsget with configDir as the config directory, set through WSGET_CONFIG_DIR.
// It must not be empty: wsget would use ~/.wsget.
func startWsgetIn(t *testing.T, configDir string, args ...string) *process {
	t.Helper()

	p := newProcess(t, configDir, args...)
	p.cmd.Stdout = &p.stdout
	p.cmd.Stderr = &p.stderr

	if err := p.cmd.Start(); err != nil {
		t.Fatalf("failed to start wsget %q: %v", args, err)
	}

	p.watch(t, p.cmd.Wait)

	return p
}

// newProcess prepares a wsget process with args, its environment and its time limit. The caller starts it.
func newProcess(t *testing.T, configDir string, args ...string) *process {
	t.Helper()

	if configDir == "" {
		t.Fatal("the config directory is empty")
	}

	ctx, cancel := context.WithTimeout(t.Context(), runTimeout)
	t.Cleanup(cancel)

	p := &process{
		ctx:    ctx,
		cancel: cancel,
		cmd:    exec.CommandContext(ctx, wsgetPath, args...),
		done:   make(chan struct{}),
	}

	p.cmd.Env = append(os.Environ(),
		"WSGET_CONFIG_DIR="+configDir,
		// Without this, a binary built with the race detector sleeps for a second when it exits.
		"GORACE=atexit_sleep_ms=0",
		// The caller's environment must not turn colours off: only the missing terminal may.
		"NO_COLOR=",
		"TERM=xterm-256color",
	)

	return p
}

// watch marks the started process as done when wait returns, and kills it when the test ends.
// wait must return the result of cmd.Wait, after all the output of the process is collected.
func (p *process) watch(t *testing.T, wait func() error) {
	t.Helper()

	go func() {
		defer close(p.done)

		p.err = wait()
	}()

	t.Cleanup(func() {
		p.cancel()
		<-p.done
	})
}

// args returns the arguments the process was started with.
func (p *process) args() []string {
	return p.cmd.Args[1:]
}

// waitUntil waits until reached returns true. The event names what is waited for in a failure message.
// The test fails, showing the output, if the process exits or runs out of its time limit first.
func (p *process) waitUntil(t *testing.T, event string, reached func() bool) {
	t.Helper()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for !reached() {
		select {
		case <-p.done:
			res := result{stdout: p.stdout.String(), stderr: p.stderr.String()}
			t.Fatalf("wsget %q ended (%v) before %s\n%s", p.args(), p.err, event, res.output())
		case <-ticker.C:
		}
	}
}

// signal sends sig to the process.
func (p *process) signal(t *testing.T, sig os.Signal) {
	t.Helper()

	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Fatalf("failed to send %q to wsget %q: %v", sig, p.args(), err)
	}
}

// wait waits for the process to exit.
// It returns the output and the exit code. A non-zero exit code is not a failure: the caller checks it.
// The test fails, showing the output, if the process does not exit within runTimeout, is ended by a signal
// or reports a data race.
func (p *process) wait(t *testing.T) result {
	t.Helper()

	<-p.done

	res := result{stdout: p.stdout.String(), stderr: p.stderr.String(), exitCode: p.cmd.ProcessState.ExitCode()}

	if p.ctx.Err() != nil {
		t.Fatalf("wsget %q did not exit within %s and was killed\n%s", p.args(), runTimeout, res.output())
	}

	// An ExitError with an exit code is a process that ended on its own; the code is -1 after a signal.
	var exitErr *exec.ExitError
	if p.err != nil && (!errors.As(p.err, &exitErr) || res.exitCode < 0) {
		t.Fatalf("failed to run wsget %q: %v\n%s", p.args(), p.err, res.output())
	}

	// In a terminal, stderr is part of stdout.
	if strings.Contains(res.stdout+res.stderr, raceReport) {
		t.Fatalf("wsget %q reported a data race\n%s", p.args(), res.output())
	}

	return res
}

// output returns the stdout and stderr of the process, labelled, for a failure message.
// Characters that move the cursor are made visible, so they cannot erase parts of the message.
func (r result) output() string {
	return visible("--- stdout ---\n" + r.stdout + "\n--- stderr ---\n" + r.stderr)
}

// visible returns s with the characters that start an escape code or move the cursor back written out.
func visible(s string) string {
	return strings.NewReplacer("\x1b", `\x1b`, "\r", `\r`, "\b", `\b`).Replace(s)
}
