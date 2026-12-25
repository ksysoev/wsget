package core

import (
	"context"
	"encoding/base64"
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
)

var ErrInterrupted = fmt.Errorf("interrupted")

type CLI struct {
	formater    Formater
	wsConn      ConnectionHandler
	editor      Editor
	inputStream chan KeyEvent
	messages    chan Message
	done        chan struct{}
	output      io.Writer
	cmdFactory  CommandFactory
}

type RunOptions struct {
	OutputFile  io.Writer
	Commands    []Executer
	Interactive bool
}

type Formater interface {
	FormatMessage(msgType string, msgData string) (string, error)
	FormatForFile(msgType string, msgData string) (string, error)
}

type CommandFactory interface {
	Create(raw string) (Executer, error)
}

type ExecutionContext interface {
	Print(data string, attr ...color.Attribute) error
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

func (c *CLI) OnKeyEvent(event KeyEvent) {
	select {
	case c.inputStream <- event:
	case <-c.done:
	}
}

func (c *CLI) onMessage(ctx context.Context, msg Message) {
	select {
	case c.messages <- msg:
	case <-ctx.Done():
	case <-c.done:
	}
}

// Run runs the CLI with the provided options.
// It first executes opts.Commands in order, then listens for key events and incoming
// messages and executes the command each of them maps to, until ctx is cancelled.
// It returns nil when ctx is cancelled, and an error if a command fails to be
// created or executed.
func (c *CLI) Run(ctx context.Context, opts RunOptions) error {
	defer func() {
		close(c.done)

		if opts.Interactive {
			c.showCursor()
		}
	}()

	if opts.Interactive {
		c.hideCursor()
		_, _ = fmt.Fprintln(c.output, WelcomMessage)
	}

	exCtx := newExecutionContext(ctx, c, opts.OutputFile)

	// Pending commands are drained before any key event or message is taken, so a
	// command that waits for a response receives it instead of the loop.
	for _, cmd := range opts.Commands {
		if ctx.Err() != nil {
			return nil
		}

		if err := execute(exCtx, cmd); err != nil {
			return err
		}
	}

	for {
		select {
		case event := <-c.inputStream:
			if err := c.handleKeyEvent(exCtx, event); err != nil {
				return err
			}
		case msg := <-c.messages:
			raw := fmt.Sprintf("print %s %s", msg.Type.String(), msg.Data)
			if err := c.createAndExecute(exCtx, raw, "print"); err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
}

// handleKeyEvent executes the command bound to the given key event in connection mode.
// Key events without a binding are ignored.
// It returns an error if the bound command fails to be created or executed.
func (c *CLI) handleKeyEvent(exCtx ExecutionContext, event KeyEvent) error {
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

type MessageType uint8

const (
	Request MessageType = iota
	Response
	RequestBinary
	ResponseBinary
)

func (mt MessageType) String() string {
	switch mt {
	case Request:
		return "Request"
	case Response:
		return "Response"
	case RequestBinary:
		return "RequestBinary"
	case ResponseBinary:
		return "ResponseBinary"
	default:
		return "Not defined"
	}
}

type Message struct {
	Data string      `json:"data"`
	Type MessageType `json:"type"`
}
