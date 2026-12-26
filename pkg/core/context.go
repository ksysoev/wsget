package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/fatih/color"
	"github.com/ksysoev/wsget/pkg/terminal"
)

type executionContext struct {
	cli        *CLI
	outputFile io.Writer
	ctx        context.Context
}

// newExecutionContext creates a new executionContext instance for the provided CLI and output file.
// It takes cli of type *CLI, which manages command-line interactions, and outputFile of type io.Writer for output operations.
// It returns an *executionContext initialized with the given CLI and output writer.
func newExecutionContext(ctx context.Context, cli *CLI, outputFile io.Writer) *executionContext {
	return &executionContext{
		ctx:        ctx,
		cli:        cli,
		outputFile: outputFile,
	}
}

// Print writes the given data to the CLI's output with optional color attributes.
// It takes data of type string, which is the text to be printed, and attr, variadic arguments of type color.Attribute for styling.
// It returns an error if writing to the CLI's output fails.
func (c *executionContext) Print(data string, attr ...color.Attribute) error {
	_, err := color.New(attr...).Fprint(c.cli.output, data)
	return err
}

// PrintText writes the given data to the CLI's output like Print, for text that can hold control characters.
// It takes data of type string, which must not hold color codes of its own, and attr, the attributes for styling.
// If the output is a terminal, the control characters in data are escaped, and the styling still works.
// It returns an error if writing to the CLI's output fails.
func (c *executionContext) PrintText(data string, attr ...color.Attribute) error {
	if terminal.IsTerminal(c.cli.output) {
		data = terminal.EscapeControls(data)
	}

	return c.Print(data, attr...)
}

// PrintToFile writes the given data to the specified output file in the execution context.
// It takes data of type string, which is the content to be written to the file.
// The data is written as it is, unless the output file is a terminal, such as /dev/tty: there its control characters
// are escaped, as in the messages shown on a terminal.
// It returns an error if writing to the output file fails or if there is an I/O issue.
func (c *executionContext) PrintToFile(data string) error {
	if c.outputFile == nil {
		return nil
	}

	return terminal.Fprintf(c.outputFile, "%s\n", data)
}

// FormatMessage formats a Message based on its type and data.
// It takes msg of type Message and noColor of type bool to control if color formatting is applied.
// It returns a string containing the formatted message and an error if message formatting fails.
func (c *executionContext) FormatMessage(msg Message, noColor bool) (string, error) {
	if noColor {
		return c.cli.formater.FormatForFile(msg.Type, msg.Data)
	}

	return c.cli.formater.FormatMessage(msg.Type, msg.Data)
}

// SendRequest sends a request message through the execution context's WebSocket connection.
// It takes req of type string, which represents the request to be sent.
// It returns an error if the WebSocket connection fails to send the request, and one that wraps ErrExit if
// Ctrl+C interrupts it.
func (c *executionContext) SendRequest(req string) error {
	return c.cli.interruptible(c.ctx, func(ctx context.Context) error {
		return c.cli.wsConn.Send(ctx, req)
	})
}

// SendBinaryRequest sends binary data as a request through the execution context's WebSocket connection.
// It takes data of type []byte, which represents the binary data to be sent.
// It returns an error if the WebSocket connection fails to send the binary data, and one that wraps ErrExit if
// Ctrl+C interrupts it.
func (c *executionContext) SendBinaryRequest(data []byte) error {
	return c.cli.interruptible(c.ctx, func(ctx context.Context) error {
		return c.cli.wsConn.SendBinary(ctx, data)
	})
}

// Ping sends a ping through the execution context's WebSocket connection and waits for the pong.
// The pong is only seen while the connection keeps reading, so messages that arrive
// during the wait are received and held; WaitForResponse and the run loop consume
// them, oldest first, before waiting for new ones.
// It returns an error if the ping fails, if the context is cancelled, or if no pong
// arrives within the ping time limit; the latter wraps context.DeadlineExceeded.
// If Ctrl+C interrupts the ping, the error wraps ErrExit.
func (c *executionContext) Ping() error {
	return c.cli.interruptible(c.ctx, c.ping)
}

// ping is Ping with parent as the context that cancels it.
func (c *executionContext) ping(parent context.Context) error {
	limit := c.cli.pingTimeout
	if limit <= 0 {
		limit = DefaultPingTimeout
	}

	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()

	// Buffered, so the goroutine never outlives the ping: wsConn.Ping returns once
	// the pong arrives, the connection fails or ctx is done.
	done := make(chan error, 1)

	go func() {
		done <- c.cli.wsConn.Ping(ctx)
	}()

	for {
		select {
		case err := <-done:
			if ctxErr := parent.Err(); ctxErr != nil {
				return fmt.Errorf("ping interrupted: %w", ctxErr)
			}

			// Only the ping's own limit is reported as a missing pong; a failure that
			// ends the ping sooner is reported as it is.
			if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("no pong received within %v: %w", limit, context.DeadlineExceeded)
			}

			return err
		case msg := <-c.cli.messages:
			c.cli.held = append(c.cli.held, msg)
		}
	}
}

// WaitForResponse waits for a response message from the CLI within a specified timeout period.
// It takes timeout of type time.Duration to define the maximum wait time. If timeout is 0, it waits indefinitely.
// A message held while a ping was waiting is returned first, without waiting.
// It returns a Message containing the received data and an error if the context deadline exceeds or other issues occur.
// If Ctrl+C interrupts the wait, the error wraps ErrExit.
func (c *executionContext) WaitForResponse(timeout time.Duration) (Message, error) {
	var msg Message

	err := c.cli.interruptible(c.ctx, func(ctx context.Context) (err error) {
		msg, err = c.waitForResponse(ctx, timeout)

		return err
	})

	return msg, err
}

// waitForResponse is WaitForResponse with ctx as the context that cancels it.
func (c *executionContext) waitForResponse(ctx context.Context, timeout time.Duration) (Message, error) {
	if msg, ok := c.cli.takeHeld(); ok {
		return msg, nil
	}

	if timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	select {
	case msg := <-c.cli.messages:
		return msg, nil
	case <-ctx.Done():
		return Message{}, ctx.Err()
	}
}

// Sleep waits for the given duration or until the session context is cancelled.
// It takes d of type time.Duration, the time to wait.
// It returns nil after the full wait, and an error that wraps the context error
// if the context is cancelled before or during the wait. If Ctrl+C interrupts the wait, the error wraps ErrExit.
func (c *executionContext) Sleep(d time.Duration) error {
	return c.cli.interruptible(c.ctx, func(ctx context.Context) error {
		return sleep(ctx, d)
	})
}

// sleep waits for d or until ctx is cancelled. See Sleep for what it returns.
func sleep(ctx context.Context, d time.Duration) error {
	// Checked first so that a cancelled context always wins, even for a zero duration.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("sleep interrupted: %w", err)
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("sleep interrupted: %w", ctx.Err())
	}
}

// EditorMode allows the user to edit text in an editor with a provided initial buffer.
// It takes initBuffer of type string, which initializes the editor with existing content.
// It returns a string containing the final edited content and an error if the editing process fails.
func (c *executionContext) EditorMode(initBuffer string) (string, error) {
	return c.edit(c.cli.editor.Edit, initBuffer)
}

// CommandMode initiates command mode in the editor with the provided initial buffer.
// It takes initBuffer of type string, which is the input buffer to initialize the command mode.
// It returns a string representing the final buffer after editing and an error if command mode fails.
func (c *executionContext) CommandMode(initBuffer string) (string, error) {
	return c.cli.editor.CommandMode(c.ctx, initBuffer)
}

// BinaryMode initiates binary edit mode in the editor with the provided initial buffer.
// It takes initBuffer of type string, which is the input buffer to initialize the binary edit mode.
// It returns a string representing the final buffer after editing and an error if binary edit mode fails.
func (c *executionContext) BinaryMode(initBuffer string) (string, error) {
	return c.edit(c.cli.editor.BinaryEdit, initBuffer)
}

// edit runs an editor that saves its text when the connection ends.
// It takes editor, the method of the editor to run, and initBuffer of type string, the text to start with.
// It returns the result of the editor. If the session is already over and Ctrl+C was pressed but not taken by anyone,
// it returns errCtrlC without opening the editor: the user ended the session, not the connection.
func (c *executionContext) edit(editor func(context.Context, string) (string, error), initBuffer string) (string, error) {
	if c.ctx.Err() != nil && c.cli.keys.hasCtrlC() {
		return "", errCtrlC
	}

	ctx, closed := c.editorContext()
	defer closed()

	return editor(ctx, initBuffer)
}

// editorContext returns the context for an editor that saves its text when the connection ends.
// It is cancelled together with the session context and with the same cause. But if the connection ended, the editor
// first gets the keys that wait in the queue, so that they are not missing in the saved text and Ctrl+C is not missed.
// Keys that the keyboard has not passed on yet are lost.
// The caller must call the returned function when the editor is closed.
func (c *executionContext) editorContext() (ctx context.Context, closed func()) {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(c.ctx))

	stop := context.AfterFunc(c.ctx, func() {
		cause := context.Cause(c.ctx)
		if errors.Is(cause, ErrConnectionEnded) {
			c.cli.keys.waitEmpty(ctx.Done())
		}

		cancel(cause)
	})

	return ctx, func() {
		stop()
		cancel(nil)
	}
}

// CreateCommand creates an Executer from a raw command string.
// It takes a raw string representing the command to be created.
// It returns an Executer and an error if the command cannot be created.
func (c *executionContext) CreateCommand(raw string) (Executer, error) {
	return c.cli.cmdFactory.Create(raw)
}
