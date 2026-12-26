//go:build e2e

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeScript writes commands to a YAML script file, one list item each, and returns its path.
// The commands are written as they are: one that is not a plain YAML string must come quoted.
func writeScript(t *testing.T, commands ...string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "script.yaml")
	content := "- " + strings.Join(commands, "\n- ") + "\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestScript_RunsCommandsInOrder(t *testing.T) {
	srv := startServer(t, echo)

	// Every request is followed by a wait for its echo, so the server has read them all when wsget exits.
	script := writeScript(t,
		"send first",
		"wait 5",
		"sendbin AAEC/w==",
		"wait 5",
		"ping",
		"sleep 1",
		"repeat 2 send again",
		"repeat 2 wait 5",
		"exit",
		"send after exit",
	)

	res := runWsget(t, srv.url, "-i", script)

	assert.Equal(t, 0, res.exitCode)
	assert.Empty(t, res.stderr)
	// The time a ping takes changes on every run.
	assert.Regexp(t, `^->\nfirst\n<-\nfirst\n`+
		`0101 ->\nAAEC/w==\n0101 <-\nAAEC/w==\n`+
		`-> ping\n<- pong, [^\n]+\n`+
		`->\nagain\n->\nagain\n<-\nagain\n<-\nagain\n$`, res.stdout)
	assert.Equal(t, []message{
		text("first"),
		binary("\x00\x01\x02\xff"),
		text("again"),
		text("again"),
	}, srv.messages())
}

func TestScript_SleepDelaysNextCommand(t *testing.T) {
	gaps := make(chan time.Duration, 1)

	srv := startServer(t, func(ctx context.Context, s *server, c *websocket.Conn) {
		msg, err := s.read(ctx, c)
		if err != nil {
			return
		}

		// wsget starts to sleep only after it gets the reply, so the gap is never shorter than the sleep.
		replied := time.Now()

		if err := c.Write(ctx, msg.kind, []byte(msg.data)); err != nil {
			return
		}

		if _, err := s.read(ctx, c); err != nil {
			return
		}

		gaps <- time.Since(replied)

		_ = c.Write(ctx, websocket.MessageText, []byte("done"))
		_, _ = s.read(ctx, c)
	})

	res := runWsget(t, srv.url, "-i", writeScript(t, "send before", "wait 5", "sleep 1", "send after", "wait 5", "exit"))

	require.Equal(t, 0, res.exitCode, res.output())
	assert.Equal(t, "->\nbefore\n<-\nbefore\n->\nafter\n<-\ndone\n", res.stdout)
	assert.GreaterOrEqual(t, <-gaps, time.Second)
}

func TestScript_TakesGreetingBeforeRequest(t *testing.T) {
	srv := startServer(t, greet("welcome"))

	// The script from the README for a server that sends a greeting first.
	script := writeScript(t, "wait 5", `send {"my":"payload"}`, "wait 5", "exit")

	res := runWsget(t, srv.url, "-i", script)

	assert.Equal(t, 0, res.exitCode)
	assert.Equal(t, "<-\nwelcome\n"+
		"->\n{\n  \"my\": \"payload\"\n}\n"+
		"<-\n{\n  \"my\": \"payload\"\n}\n", res.stdout)
	assert.Empty(t, res.stderr)
	assert.Equal(t, []message{text(`{"my":"payload"}`)}, srv.messages())
}

func TestRequest_TakesGreetingAsReply(t *testing.T) {
	srv := startServer(t, greet("welcome"))

	res := runWsget(t, srv.url, "-r", "hello", "-w", "5")

	assert.Equal(t, 0, res.exitCode)
	assert.Equal(t, "->\nhello\n<-\nwelcome\n", res.stdout)
	assert.Empty(t, res.stderr)
}
