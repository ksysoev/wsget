//go:build e2e

package e2e

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// keyColon opens command mode, as keyEnter opens the request editor and keyCtrlB the binary editor.
const keyColon = ":"

// The text each editor shows when it opens.
const (
	requestPrompt = "->"
	commandPrompt = ":"
	binaryPrompt  = "0101 ->"
)

func TestCommandMode_RunsCommands(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	writeMacro(t, configDir, "greet.yaml", macroFile(serverDomain, "greet",
		`"send {{index .Args 0}} greets {{index .Args 1}}"`))

	term := startEditorIn(t, configDir, srv.url)
	term.leaveEditor(t)

	term.open(t, keyColon, commandPrompt)
	term.submit(t, "send two words")
	term.waitForReply(t, "two words")

	term.open(t, keyColon, commandPrompt)
	term.submit(t, "greet Alice Bob")
	term.waitForReply(t, "Alice greets Bob")

	term.open(t, keyColon, commandPrompt)
	term.typeText(t, "exit")
	term.quit(t, keyEnter)

	assert.Equal(t, []message{text("two words"), text("Alice greets Bob")}, srv.messages())
}

func TestCommandMode_InvalidCommandKeepsSession(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.leaveEditor(t)

	term.open(t, keyColon, commandPrompt)
	term.submit(t, "nonsense")
	term.waitFor(t, "Invalid command: nonsense (unknown command: nonsense)")

	term.open(t, keyEnter, requestPrompt)
	term.submit(t, "hello")
	term.waitForReply(t, "hello")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("hello")}, srv.messages())
}

func TestBinaryEditor_SendsDecodedBytes(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.leaveEditor(t)

	term.open(t, keyCtrlB, binaryPrompt)
	term.submit(t, "AAEC/w==")
	term.waitFor(t, "0101 <-")
	term.waitFor(t, "AAEC/w==")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{binary("\x00\x01\x02\xff")}, srv.messages())
}

func TestBinaryEditor_InvalidBase64KeepsSession(t *testing.T) {
	srv := startServer(t, echo)

	term := startEditor(t, srv.url)
	term.leaveEditor(t)

	term.open(t, keyCtrlB, binaryPrompt)
	term.submit(t, "not base64")
	term.waitFor(t, "Invalid binary request: not base64 (invalid base64: ")

	term.open(t, keyEnter, requestPrompt)
	term.submit(t, "hello")
	term.waitForReply(t, "hello")

	term.quit(t, keyEsc)
	assert.Equal(t, []message{text("hello")}, srv.messages())
}
