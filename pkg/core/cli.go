package core

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/fatih/color"
)

const (
	HideCursor = "\x1b[?25l"
	ShowCursor = "\x1b[?25h"

	ClearTerminal = "\u001B[H\u001B[2J"
	WelcomMessage = "Use Enter to input request and send it, Ctrl+C to exit"

	// DefaultPingTimeout is how long a ping waits for the pong before it fails.
	DefaultPingTimeout = 10 * time.Second
)

// ErrInterrupted is returned when a session is interrupted: by the user leaving the editor or a picker with
// Ctrl+C, by a completed exit command (see ErrExit), or by the editor when the session context is cancelled.
var ErrInterrupted = fmt.Errorf("interrupted")

// ErrExit is returned by a completed exit command, and by a command that Ctrl+C interrupted: the session ends
// because it was asked to.
// It wraps ErrInterrupted, so errors.Is matches both.
var ErrExit = fmt.Errorf("exit: %w", ErrInterrupted)

// ErrCommandsUnfinished matches, via errors.Is, any error Run returns because the commands of
// RunOptions.Commands did not all finish: one of them failed, or the context was cancelled before the last
// of them ran. A completed exit command does not count as unfinished.
var ErrCommandsUnfinished = errors.New("commands not finished")

// ErrConnectionEnded matches, via errors.Is, the cause of a session context that was cancelled because the
// connection ended, whatever the reason: a normal close by the server, a close with an error or a lost network.
// A context cancelled by the user or on a signal has another cause.
var ErrConnectionEnded = errors.New("connection ended")

// unfinishedError marks an error that stopped the commands of RunOptions.Commands before they all finished.
// It keeps the message of the error it wraps and matches ErrCommandsUnfinished with errors.Is.
type unfinishedError struct {
	err error
}

// Error returns the message of the wrapped error, unchanged.
func (e unfinishedError) Error() string {
	return e.err.Error()
}

// Unwrap returns the wrapped error, so errors.Is and errors.As see the cause.
func (e unfinishedError) Unwrap() error {
	return e.err
}

// Is reports whether target is ErrCommandsUnfinished.
func (e unfinishedError) Is(target error) bool {
	return target == ErrCommandsUnfinished
}

type CLI struct {
	formater    Formater
	wsConn      ConnectionHandler
	editor      Editor
	inputStream chan KeyEvent
	messages    chan Message
	done        chan struct{}
	output      io.Writer
	cmdFactory  CommandFactory
	// held keeps the messages received while a ping waited for its pong, oldest first.
	// It is only used by the goroutine that runs commands.
	held        []Message
	keys        keyQueue
	pingTimeout time.Duration
}

type RunOptions struct {
	OutputFile io.Writer
	// OutputLimit limits how long the output of the CLI, the output file included, may block after Ctrl+C.
	// If it is nil, the end of the run waits until everything is written.
	OutputLimit OutputLimit
	Commands    []Executer
	Interactive bool
}

// OutputLimit limits how long writes may block once the session is interrupted. Its methods must not block.
type OutputLimit interface {
	// Start tells that the session was interrupted. From then on the time for writes is limited.
	// It does nothing if the limit is started already.
	Start()
	// Stop tells that the session goes on, so writes may take as long as they need again.
	Stop()
	// Finish tells that all the output of the session is written or dropped. If the limit is started, it gives some
	// time to the codes that restore the terminal.
	Finish()
}

type Formater interface {
	FormatMessage(msgType MessageType, msgData string) (string, error)
	FormatForFile(msgType MessageType, msgData string) (string, error)
}

type CommandFactory interface {
	Create(raw string) (Executer, error)
}

type ExecutionContext interface {
	Print(data string, attr ...color.Attribute) error
	// PrintText is Print for text that can hold control characters, such as text from a macro file.
	// If the output is a terminal, they are escaped, so data must not hold color codes of its own.
	PrintText(data string, attr ...color.Attribute) error
	PrintToFile(data string) error
	FormatMessage(msg Message, noColor bool) (string, error)
	SendRequest(req string) error
	SendBinaryRequest(data []byte) error
	WaitForResponse(timeout time.Duration) (Message, error)
	EditorMode(initBuffer string) (string, error)
	CommandMode(initBuffer string) (string, error)
	BinaryMode(initBuffer string) (string, error)
	CreateCommand(raw string) (Executer, error)
	Ping() error
	// Sleep waits for d or until the session context is cancelled.
	// It returns nil after the full wait and an error that wraps the context
	// error when the wait is cut short, or ErrExit when Ctrl+C cuts it short.
	Sleep(d time.Duration) error
}

type Editor interface {
	Edit(ctx context.Context, initBuffer string) (string, error)
	CommandMode(ctx context.Context, initBuffer string) (string, error)
	BinaryEdit(ctx context.Context, initBuffer string) (string, error)
	SetInput(input <-chan KeyEvent)
}

type Executer interface {
	Execute(ExecutionContext) (Executer, error)
}

type ConnectionHandler interface {
	SetOnMessage(func(context.Context, []byte, bool))
	Send(ctx context.Context, msg string) error
	SendBinary(ctx context.Context, data []byte) error
	Ping(ctx context.Context) error
}

// NewCLI creates a new CLI instance with the given wsConn, input, and output.
// It returns an error if it fails to get the current user, create the necessary directories,
// load the macro for the domain, or initialize the CLI instance.
func NewCLI(cmdFactory CommandFactory, wsConn ConnectionHandler, output io.Writer, editor Editor, formater Formater) *CLI {
	c := &CLI{
		formater:    formater,
		editor:      editor,
		wsConn:      wsConn,
		inputStream: make(chan KeyEvent),
		messages:    make(chan Message),
		done:        make(chan struct{}),
		output:      output,
		cmdFactory:  cmdFactory,
		pingTimeout: DefaultPingTimeout,
	}

	wsConn.SetOnMessage(func(ctx context.Context, msg []byte, isBinary bool) {
		if isBinary {
			data := base64.StdEncoding.EncodeToString(msg)
			c.onMessage(ctx, Message{
				Data: data,
				Type: ResponseBinary,
			})

			return
		}

		c.onMessage(ctx, Message{
			Data: string(msg),
			Type: Response,
		})
	})

	editor.SetInput(c.inputStream)

	return c
}

// OnKeyEvent takes a key from the keyboard. It never blocks.
// Ctrl+C interrupts a running command that sends or waits, which ends the session. Any other key pressed
// while a command runs is kept until the command is done. After Run has returned, keys are dropped.
func (c *CLI) OnKeyEvent(event KeyEvent) {
	select {
	case <-c.done:
		return
	default:
	}

	if c.keys.push(event) {
		go c.keys.deliver(c.inputStream, c.done)
	}
}

func (c *CLI) onMessage(ctx context.Context, msg Message) {
	select {
	case c.messages <- msg:
	case <-ctx.Done():
	case <-c.done:
	}
}

// takeHeld removes and returns the oldest message held while a ping was waiting.
// It returns false if no message is held.
func (c *CLI) takeHeld() (Message, bool) {
	if len(c.held) == 0 {
		return Message{}, false
	}

	msg := c.held[0]
	c.held = c.held[1:]

	return msg, true
}

// Run runs the CLI with the provided options.
// It first executes opts.Commands in order, then listens for key events and incoming
// messages and executes the command each of them maps to, until ctx is cancelled.
// Messages held while a ping was waiting are printed before any new event is taken,
// and before Run returns, however the session ends: they were already received, so none is lost.
// It returns nil when ctx is cancelled after opts.Commands finished, and an error if a
// command fails to be created or executed; a command interrupted by the cancellation fails
// with an error that wraps the context's error.
// An error that stopped opts.Commands before they all finished matches ErrCommandsUnfinished:
// the error of a failed command, or the context's error when ctx is cancelled before the last
// of them ran. A completed exit command, or a command interrupted by Ctrl+C, is returned as ErrExit and
// does not match it. If a held message fails to print after an exit command, that error is returned instead.
// Ctrl+C starts opts.OutputLimit. A later key stops it if the session goes on, as after closing the fuzzy search.
func (c *CLI) Run(ctx context.Context, opts RunOptions) error {
	c.keys.setLimit(opts.OutputLimit)

	defer func() {
		if opts.OutputLimit != nil {
			opts.OutputLimit.Finish()
		}

		if opts.Interactive {
			c.showCursor()
		}

		// Last, because Ctrl+C must work until everything is written.
		close(c.done)
	}()

	if opts.Interactive {
		c.hideCursor()
		_, _ = fmt.Fprintln(c.output, WelcomMessage)
	}

	exCtx := newExecutionContext(ctx, c, opts.OutputFile)

	err := c.run(ctx, exCtx, opts.Commands)

	flushErr := c.flushHeld(exCtx)

	// Ctrl+C that arrives just as a send completes can still close the connection, which cancels ctx. The user
	// ended the session then, not the connection. The same holds for Ctrl+C pressed after the connection has ended,
	// while the output is still being written.
	if ctx.Err() != nil && c.keys.hasCtrlC() {
		err = errCtrlC
	}

	// Only a completed exit command would hide the loss behind a success. An interrupt stays quiet, and the error
	// of a failed command says more.
	if flushErr != nil && errors.Is(err, ErrExit) && !errors.Is(err, errCtrlC) {
		return flushErr
	}

	return err
}

// flushHeld prints the messages still held when the run ends, oldest first.
// It needs neither the connection nor the session context, so it also works after an interrupt.
// It stops at the first message that fails to print and returns the error.
func (c *CLI) flushHeld(exCtx ExecutionContext) error {
	for {
		msg, ok := c.takeHeld()
		if !ok {
			return nil
		}

		if err := c.printMessage(exCtx, msg); err != nil {
			return err
		}
	}
}

// run executes cmds in order and then serves key events and incoming messages until
// ctx is cancelled. See Run for the contract.
func (c *CLI) run(ctx context.Context, exCtx ExecutionContext, cmds []Executer) error {
	// Pending commands are drained before any key event or message is taken, so a
	// command that waits for a response receives it instead of the loop.
	for _, cmd := range cmds {
		if err := ctx.Err(); err != nil {
			return unfinishedError{err: err}
		}

		if err := execute(exCtx, cmd); err != nil {
			// A completed exit is the end the commands asked for, and Ctrl+C the end the user asked for.
			if errors.Is(err, ErrExit) {
				return err
			}

			return unfinishedError{err: err}
		}
	}

	for {
		if msg, ok := c.takeHeld(); ok {
			if err := c.printMessage(exCtx, msg); err != nil {
				return err
			}

			continue
		}

		// Checked first, because select picks at random: a key pressed after the connection has ended must not hide
		// that, for example by ending the session as if the user had left it.
		if ctx.Err() != nil {
			return nil
		}

		// Ctrl+C ends the session once it is taken, so no new message is printed before that.
		messages := c.messages
		if c.keys.hasCtrlC() {
			messages = nil
		}

		select {
		case event := <-c.inputStream:
			if err := c.handleKeyEvent(exCtx, event); err != nil {
				return err
			}
		case msg := <-messages:
			if err := c.printMessage(exCtx, msg); err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
}

// printMessage executes the print command for a message received from the server.
// It returns an error if the command fails to be created or executed.
func (c *CLI) printMessage(exCtx ExecutionContext, msg Message) error {
	raw := fmt.Sprintf("print %s %s", msg.Type.String(), msg.Data)

	return c.createAndExecute(exCtx, raw, "print")
}

// handleKeyEvent executes the command bound to the given key event in connection mode.
// Key events without a binding are ignored.
// It returns an error if the bound command fails to be created or executed.
func (c *CLI) handleKeyEvent(exCtx ExecutionContext, event KeyEvent) error {
	if event.IsAlt() {
		return nil
	}

	switch event.Key {
	case KeyEsc, KeyCtrlC, KeyCtrlD:
		return c.createAndExecute(exCtx, "exit", "exit")
	case KeyCtrlL:
		_, _ = fmt.Fprintln(c.output, ClearTerminal+WelcomMessage)

		return nil
	case KeyEnter:
		return c.createAndExecute(exCtx, "edit", "edit")
	case KeyCtrlB:
		return c.createAndExecute(exCtx, "editbin", "editbin")
	default:
		if event.Key > 0 || event.Rune != ':' {
			return nil
		}

		return c.createAndExecute(exCtx, "editcmd", "edit")
	}
}

// createAndExecute creates a command from its raw text and executes it.
// It takes raw, the command text passed to the factory, and name, which labels the
// command in the error returned when the factory fails.
// It returns an error if the command fails to be created or executed.
func (c *CLI) createAndExecute(exCtx ExecutionContext, raw, name string) error {
	cmd, err := c.cmdFactory.Create(raw)
	if err != nil {
		return fmt.Errorf("fail to create %s command: %w", name, err)
	}

	return execute(exCtx, cmd)
}

// execute runs cmd and every follow-up command it returns, until none is left.
// It returns an error if any of them fails.
func execute(exCtx ExecutionContext, cmd Executer) error {
	var err error

	for cmd != nil {
		cmd, err = cmd.Execute(exCtx)
		if err != nil {
			return fmt.Errorf("failed to execute command: %w", err)
		}
	}

	return nil
}

// hideCursor hides the cursor in the terminal output.
func (c *CLI) hideCursor() {
	_, _ = fmt.Fprint(c.output, HideCursor)
}

// showCursor shows the cursor in the terminal output.
func (c *CLI) showCursor() {
	_, _ = fmt.Fprint(c.output, ShowCursor)
}

// MessageType tells the direction of a message and whether its payload is binary.
type MessageType uint8

const (
	Request MessageType = iota
	Response
	RequestBinary
	ResponseBinary
)

// messageTypeNames is the only place that gives message types their names:
// String and ParseMessageType both read it.
var messageTypeNames = map[MessageType]string{
	Request:        "Request",
	Response:       "Response",
	RequestBinary:  "RequestBinary",
	ResponseBinary: "ResponseBinary",
}

// String returns the name of the message type, as used by the print command.
// It returns "Not defined" for a value that is not a defined message type.
func (mt MessageType) String() string {
	if name, ok := messageTypeNames[mt]; ok {
		return name
	}

	return "Not defined"
}

// ParseMessageType returns the message type with the given name, as String reports it.
// It returns an error if no message type has that name.
func ParseMessageType(name string) (MessageType, error) {
	for msgType, typeName := range messageTypeNames {
		if typeName == name {
			return msgType, nil
		}
	}

	return 0, fmt.Errorf("invalid message type: %s", name)
}

type Message struct {
	Data string      `json:"data"`
	Type MessageType `json:"type"`
}
