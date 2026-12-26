package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"time"

	"github.com/mattn/go-isatty"
	"golang.org/x/sync/errgroup"

	"github.com/ksysoev/wsget/pkg/core"
	command2 "github.com/ksysoev/wsget/pkg/core/command"
	"github.com/ksysoev/wsget/pkg/core/edit"
	"github.com/ksysoev/wsget/pkg/core/formater"
	"github.com/ksysoev/wsget/pkg/input"
	"github.com/ksysoev/wsget/pkg/output"
	"github.com/ksysoev/wsget/pkg/repo/history"
	"github.com/ksysoev/wsget/pkg/repo/macro"
	"github.com/ksysoev/wsget/pkg/terminal"
	"github.com/ksysoev/wsget/pkg/ws"
	"github.com/spf13/cobra"
)

const (
	macroDir              = "macro"
	historyFilename       = "history"
	historyCmdFilename    = "cmd_history"
	historyBinaryFilename = "history_binary"
	// configDirMode is the mode of a config directory that is created: only its owner can enter it.
	// A directory that already exists keeps its mode.
	configDirMode    = 0o700
	defaultConfigDir = ".wsget"
	// outputFileMode is the mode, before umask, of an output file that is created. It is the mode os.Create uses.
	outputFileMode = 0o666
)

// errUnfinished is the error of a session whose server closed the connection normally while commands queued
// by -r, -w or -i were not finished. It does not wrap ws.ErrNormalClosure: it is a failure, not a notice.
var errUnfinished = errors.New("connection closed by the server before the commands finished")

// reportedError marks the error of a failed session that was already written to stderr.
// The caller must not print it again; it only has to turn it into a non-zero exit code.
type reportedError struct {
	err error
}

// Error returns the message of the wrapped error, unchanged.
func (e reportedError) Error() string {
	return e.err.Error()
}

// Unwrap returns the wrapped error, so errors.Is and errors.As see the cause.
func (e reportedError) Unwrap() error {
	return e.err
}

// connectionError marks the error the connection ended with. It becomes the cause of the cancelled session context.
// It keeps the message of the error it wraps and matches core.ErrConnectionEnded with errors.Is.
type connectionError struct {
	err error
}

// Error returns the message of the wrapped error, unchanged.
func (e connectionError) Error() string {
	return e.err.Error()
}

// Unwrap returns the wrapped error, so errors.Is and errors.As see the cause.
func (e connectionError) Unwrap() error {
	return e.err
}

// Is reports whether target is core.ErrConnectionEnded.
func (e connectionError) Is(target error) bool {
	return target == core.ErrConnectionEnded
}

// createConnectRunner creates a runner function for the connect command.
// It takes a single parameter args of type *flags.
// It returns a function that takes a *cobra.Command and a slice of strings, and returns an error.
// The returned function calls runConnectCmd with the provided command, args, and unnamedArgs.
// It returns an error if runConnectCmd encounters any issues. The error of a failed session is already
// written to stderr, so the returned function tells cobra to print neither the error nor the usage text
// for it; an error from before the session started is left for cobra to print.
func createConnectRunner(args *flags) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, unnamedArgs []string) error {
		err := runConnectCmd(cmd.Context(), args, unnamedArgs)

		var reported reportedError
		if errors.As(err, &reported) {
			cmd.SilenceErrors = true
			cmd.SilenceUsage = true
		}

		return err
	}
}

// runConnectCmd establishes a WebSocket connection and starts a CLI client session.
// It takes ctx of type context.Context, args of type *flags, and unnamedArgs of type []string.
// It returns an error if the arguments are invalid or the session cannot be set up, and nil if the session
// ends the way it was asked to: ctx is cancelled, Ctrl+C is pressed while connecting or while a command runs, an
// exit command completes, or the server closes the connection normally with no command queued by -r, -w or -i left
// unfinished.
// Once the session is interrupted, output that its reader does not take within output.DrainTime is dropped, with a
// warning on stderr.
// A session that ends with an error writes one "Error: ..." line to stderr and returns that error as a
// reportedError, so the caller exits with a non-zero code without printing it again.
func runConnectCmd(ctx context.Context, args *flags, unnamedArgs []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	wsURL := unnamedArgs[0]

	if err := validateArgs(wsURL, args); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}

	// ctx is still the context of the whole session here, so dropped output ends the session as a signal does.
	limit := output.NewLimit(ctx, cancel)
	stdout := limit.Writer(os.Stdout)

	wsOpts := &ws.Options{
		SkipSSLVerification: args.insecure,
		Headers:             args.headers,
		UserAgent:           "wsget/" + args.version,
		MaxMessageSize:      args.maxMsgSize,
		Timeout:             time.Duration(args.timeout) * time.Second,
		Warnings:            os.Stderr,
	}

	if args.verbose {
		wsOpts.Output = stdout
	}

	wsConn, err := ws.New(wsURL, wsOpts)
	if err != nil {
		return fmt.Errorf("unable to connect to the server: %w", err)
	}

	defer func() { _ = wsConn.Close() }()

	if args.configDir == "" {
		currentUser, err := user.Current()
		if err != nil {
			return fmt.Errorf("fail to get current user: %s", err)
		}

		args.configDir = filepath.Join(currentUser.HomeDir, defaultConfigDir)
	}

	if err = os.MkdirAll(filepath.Join(args.configDir, macroDir), configDirMode); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	reqHistory, err := history.LoadFromFile(filepath.Join(args.configDir, historyFilename))
	if err != nil {
		return fmt.Errorf("failed to load request history: %w", err)
	}

	defer saveHistory(os.Stderr, reqHistory)

	cmdHistory, err := history.LoadFromFile(filepath.Join(args.configDir, historyCmdFilename))
	if err != nil {
		return fmt.Errorf("failed to load command history: %w", err)
	}

	defer saveHistory(os.Stderr, cmdHistory)

	binHistory, err := history.LoadFromFile(filepath.Join(args.configDir, historyBinaryFilename))
	if err != nil {
		return fmt.Errorf("failed to load binary history: %w", err)
	}

	defer saveHistory(os.Stderr, binHistory)

	macroRepo, err := macro.LoadMacroForDomain(filepath.Join(args.configDir, macroDir), wsConn.Hostname())
	if err != nil {
		return fmt.Errorf("failed to load macros for domain %q: %w", wsConn.Hostname(), err)
	}

	var cmdFactory *command2.Factory

	if macroRepo != nil {
		cmdHistory.AddWordsToIndex(macroRepo.GetNames())
		cmdFactory = command2.NewFactory(macroRepo)
	} else {
		cmdFactory = command2.NewFactory(nil)
	}

	editor := edit.NewMultiMode(stdout, reqHistory, cmdHistory, binHistory)

	client := core.NewCLI(cmdFactory, wsConn, stdout, editor, formater.NewFormat(terminal.IsTerminal(stdout)))

	inputEnabled := !args.noInput && isatty.IsTerminal(os.Stdin.Fd())
	uiInteractive := inputEnabled && isatty.IsTerminal(os.Stdout.Fd())

	opts, outputFile, err := initRunOptions(args, inputEnabled, uiInteractive)
	if err != nil {
		return fmt.Errorf("failed to initialize run options: %w", err)
	}

	opts.OutputLimit = limit

	if outputFile != nil {
		defer func() { _ = outputFile.Close() }()
	}

	// Without an output file of its own, it can still be stdout or stderr.
	if opts.OutputFile != nil {
		opts.OutputFile = limit.Writer(opts.OutputFile)
	}

	// sessionCtx is cancelled only by the caller or by Ctrl+C before the session runs; ctx below is also cancelled
	// when a goroutine of the session fails.
	sessionCtx := ctx

	// The client takes no keys until it runs, so until then the gate keeps them and handles Ctrl+C.
	keys := input.NewGate(client, cancel)

	eg, ctx := errgroup.WithContext(ctx)

	// The keyboard outlives the connection: Ctrl+C must work until the client has written its output.
	keysCtx, stopKeys := context.WithCancel(context.WithoutCancel(ctx))
	defer stopKeys()

	if inputEnabled {
		keyboard := input.NewKeyboard(keys)
		if err := keyboard.Open(os.Stderr); err != nil {
			err = fmt.Errorf("keyboard input failed: %w", err)
			reportRunError(os.Stderr, err)

			return sessionResult(err)
		}

		defer keyboard.Close()

		eg.Go(func() error {
			if err := keyboard.Run(keysCtx); err != nil {
				return fmt.Errorf("keyboard input failed: %w", err)
			}

			return nil
		})
	}

	// connErr is written by the connection goroutine and read only after eg.Wait returns.
	var connErr error

	eg.Go(func() error {
		if err := wsConn.Connect(ctx); err != nil {
			connErr = connectionError{err: fmt.Errorf("websocket connection failed: %w", err)}

			return connErr
		}

		return nil
	})

	// cliErr and outputErr are written by the CLI goroutine and read only after eg.Wait returns.
	var cliErr, outputErr error

	eg.Go(func() error {
		defer stopKeys()

		select {
		case <-ctx.Done():
		case <-wsConn.Ready():
		}

		// A connection that ended at once leaves both channels closed. It was established, so it still counts as a run.
		select {
		case <-wsConn.Ready():
		default:
			// The run never started, so none of the queued commands ran.
			cliErr = core.ErrCommandsUnfinished

			return nil
		}

		if outputFile != nil {
			if outputErr = truncateOutputFile(outputFile); outputErr != nil {
				cliErr = core.ErrCommandsUnfinished

				return outputErr
			}
		}

		// Run releases the gate even if it fails: a client that has stopped drops the keys.
		eg.Go(func() error {
			keys.Open()

			return nil
		})

		if cliErr = client.Run(ctx, *opts); cliErr != nil {
			return fmt.Errorf("CLI run failed: %w", cliErr)
		}

		return nil
	})

	runErr := eg.Wait()

	err = sessionError(sessionEnd{
		runErr:        runErr,
		connErr:       connErr,
		cliErr:        cliErr,
		outputErr:     outputErr,
		userCancelled: sessionCtx.Err() != nil,
		queued:        args.request != "" || args.inputFile != "",
	})

	reportRunError(os.Stderr, err)

	if limit.Dropped() {
		// Limited too: stderr can be the same pipe as stdout.
		limit.Finish()

		_, _ = fmt.Fprintln(limit.Writer(os.Stderr), "Warning: not all output was written, because its reader did not take it in time")
	}

	return sessionResult(err)
}

// sessionEnd holds what is known when a session is over.
type sessionEnd struct {
	// runErr is the first error of the session's goroutines.
	runErr error
	// connErr is the error the connection ended with.
	connErr error
	// cliErr is the error the CLI run ended with; it matches core.ErrCommandsUnfinished if the run never started.
	cliErr error
	// outputErr is the error of emptying the output file; the CLI run does not start after it.
	outputErr error
	// userCancelled tells that the session was cancelled on a signal or by Ctrl+C before it ran.
	userCancelled bool
	// queued tells that commands were queued by -r, -w or -i.
	queued bool
}

// sessionError picks the error that explains why a session ended.
// It takes end of type sessionEnd, what is known about the finished session.
// It returns nil if an exit command completed, Ctrl+C interrupted a command or the user cancelled the session: all
// are the end that was asked for, whatever the connection did at the same time.
// If the output file could not be emptied, it returns that error even if the server closed the connection normally:
// the file still holds the capture of an earlier run.
// If the server closed the connection normally, it returns errUnfinished when commands queued by -r, -w or -i
// did not finish, and the connection's error otherwise. A command that was writing when the server closed can
// fail first, and its error would hide the normal close behind it.
// In every other case it returns the first error of the session's goroutines.
func sessionError(end sessionEnd) error {
	if errors.Is(end.cliErr, core.ErrExit) || end.userCancelled {
		return nil
	}

	if end.outputErr != nil {
		return end.outputErr
	}

	if errors.Is(end.connErr, ws.ErrNormalClosure) {
		if end.queued && errors.Is(end.cliErr, core.ErrCommandsUnfinished) {
			return errUnfinished
		}

		return end.connErr
	}

	return end.runErr
}

// ending names the way a session ended, as far as reporting and the exit code are concerned.
type ending int

const (
	// endingQuiet is a session that ended without an error, or was cancelled or interrupted by the user.
	endingQuiet ending = iota
	// endingNotice is a session the server closed normally.
	endingNotice
	// endingFailure is a session that ended with any other error.
	endingFailure
)

// classifyEnding tells how the result of a session is reported.
// It takes err of type error, the result of the session.
// It returns endingQuiet for nil, a cancellation or an interruption, endingNotice for a normal close by the
// server, and endingFailure for any other error. reportRunError and sessionResult both rely on it, so what is
// printed as "Error: ..." and what gives a non-zero exit code cannot drift apart.
func classifyEnding(err error) ending {
	switch {
	case err == nil, errors.Is(err, context.Canceled), errors.Is(err, core.ErrInterrupted):
		return endingQuiet
	case errors.Is(err, ws.ErrNormalClosure):
		return endingNotice
	default:
		return endingFailure
	}
}

// reportRunError reports how a session ended.
// It takes stderr of type io.Writer, where the report goes, and err of type error, the result of the session.
// A session that ended without an error, or was cancelled or interrupted by the user, writes nothing.
// A normal close by the server writes one neutral notice. Any other error writes one "Error: ..." line.
// The error can hold text from the server, such as the reason for closing the connection, so its control characters
// are escaped if stderr is a terminal.
// The exit code is decided by sessionResult, which follows the same classification.
func reportRunError(stderr io.Writer, err error) {
	switch classifyEnding(err) {
	case endingQuiet:
	case endingNotice:
		_, _ = fmt.Fprintln(stderr, "Connection closed by the server")
	case endingFailure:
		_ = terminal.Fprintf(stderr, "Error: %v\n", err)
	}
}

// sessionResult turns the result of a session into the error runConnectCmd returns.
// It takes err of type error, the result of the session, already reported by reportRunError.
// It returns nil if the session did not fail, and err wrapped in a reportedError if it was reported as
// "Error: ...", so the process exits with a non-zero code and the error is not printed twice.
func sessionResult(err error) error {
	if classifyEnding(err) != endingFailure {
		return nil
	}

	return reportedError{err: err}
}

// saveHistory saves a history by closing it and reports a failed save as a warning.
// It takes stderr of type io.Writer, where the warning goes, and h of type io.Closer, the history to save.
// A failed save writes one warning line to stderr; it is not returned, so it does not change the exit code.
func saveHistory(stderr io.Writer, h io.Closer) {
	if err := h.Close(); err != nil {
		_, _ = fmt.Fprintf(stderr, "Warning: %v\n", err)
	}
}

// validateArgs checks the validity of the provided WebSocket URL and flags.
// It takes wsURL of type string and args of type *flags.
// It returns an error if the wsURL is empty or if the single response timeout is set without a request.
// If wsURL is an empty string, it returns an error indicating that the URL is required.
// If args.waitResponse is non-negative and args.request is an empty string, it returns an error indicating that the single response timeout can only be used with a request.
func validateArgs(wsURL string, args *flags) error {
	if wsURL == "" {
		return fmt.Errorf("url is required")
	}

	if args.waitResponse >= 0 && args.request == "" {
		return fmt.Errorf("single response timeout could be used only with request")
	}

	return nil
}

// initRunOptions initializes and returns a RunOptions struct based on the provided flags.
// It takes args of type *flags, which contains the command-line arguments, inputEnabled,
// which tells whether keyboard input is read, and interactive, which tells whether the
// terminal UI (cursor, welcome line) is shown.
// It returns a pointer to core.RunOptions, the opened output file and an error.
// The output file is nil if none was requested. It keeps its previous content: the caller empties it with
// truncateOutputFile once the connection is established, and closes it.
// It is also nil if stdout or stderr is redirected to the same file: the options then hold that stream, which must
// be neither emptied nor closed.
// It returns an error if it fails to open or inspect the specified output file.
func initRunOptions(args *flags, inputEnabled, interactive bool) (opts *core.RunOptions, outputFile *os.File, err error) {
	opts = &core.RunOptions{
		Interactive: interactive,
	}

	if args.outputFile != "" {
		outputFile, err = openOutputFile(args.outputFile)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to open output file: %w", err)
		}

		stream, err := sameFileStream(outputFile, os.Stdout, os.Stderr)
		if err != nil {
			_ = outputFile.Close()

			return nil, nil, err
		}

		if stream != nil {
			_ = outputFile.Close()

			opts.OutputFile, outputFile = stream, nil
		} else {
			opts.OutputFile = outputFile
		}
	}

	opts.Commands = createCommands(args, inputEnabled)

	return opts, outputFile, nil
}

// openOutputFile opens the output file and creates it if it does not exist.
// It takes path of type string, the path given by -o.
// The file is opened for reading and writing, although it is only written to: opening a named pipe that nobody reads
// yet for writing only would wait for a reader. Only if that is refused with a permission error, the file is opened
// for writing only. It happens for a file that the user may write but not read, and on macOS for /dev/stdout when
// it is a pipe.
// It returns the file with its previous content, or an error if the file cannot be opened for writing either.
func openOutputFile(path string) (*os.File, error) {
	// The same flags and mode as os.Create, without os.O_TRUNC.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, outputFileMode)
	if errors.Is(err, os.ErrPermission) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE, outputFileMode)
	}

	return f, err
}

// sameFileStream finds the stream that writes to the same regular file as the output file.
// Such a file must not be emptied, because it holds what the stream wrote and what was there before. It must also be
// written through the stream: the output file can have an offset of its own, and both would write over each other.
// It takes f of type *os.File, the opened output file, and streams, the streams to compare it with, in this order.
// The files are compared, not their names, so a link to the file counts too. A stream that cannot be inspected
// counts as another file.
// It returns the first stream that matches, or nil if there is none or f is not a regular file.
// It returns an error if the output file cannot be inspected.
func sameFileStream(f *os.File, streams ...*os.File) (*os.File, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("fail to inspect output file: %w", err)
	}

	if !info.Mode().IsRegular() {
		return nil, nil
	}

	for _, stream := range streams {
		if streamInfo, err := stream.Stat(); err == nil && os.SameFile(info, streamInfo) {
			return stream, nil
		}
	}

	return nil, nil
}

// truncateOutputFile removes the content an earlier run left in the output file.
// It takes f of type *os.File, the output file opened by initRunOptions.
// Only a regular file has content to remove; a terminal, a pipe or a device such as /dev/null is left as it is,
// because truncating it fails.
// It returns an error if the file cannot be inspected or truncated.
func truncateOutputFile(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("fail to inspect output file: %w", err)
	}

	if !info.Mode().IsRegular() {
		return nil
	}

	if err := f.Truncate(0); err != nil {
		return fmt.Errorf("fail to truncate output file: %w", err)
	}

	return nil
}

// createCommands generates a slice of core.Executer based on the provided flags.
// It takes args of type *flags, which contains the command-line arguments, and inputEnabled,
// which tells whether keyboard input is read.
// It returns a slice of core.Executer, which represents the sequence of commands to be executed.
// If args.request is not empty, it creates a Send command. If args.waitResponse is also non-negative, it
// returns one Sequence of Send, WaitForResp and Exit instead: a sequence runs to its end, so the Exit that
// follows a reply is not skipped when the connection ends right after the reply.
// If args.inputFile is not empty, it creates an InputFileCommand.
// If neither args.request nor args.inputFile is provided, it defaults to creating an Edit command when
// inputEnabled is true. With input disabled nobody could type into the editor, so it returns no
// commands and the run loop only prints incoming messages.
func createCommands(args *flags, inputEnabled bool) []core.Executer {
	var executers []core.Executer

	switch {
	case args.request != "":
		executers = []core.Executer{command2.NewSend(args.request)}

		if args.waitResponse >= 0 {
			executers = []core.Executer{command2.NewSequence([]core.Executer{
				command2.NewSend(args.request),
				command2.NewWaitForResp(time.Duration(args.waitResponse) * time.Second),
				command2.NewExit(),
			})}
		}
	case args.inputFile != "":
		executers = []core.Executer{command2.NewInputFileCommand(args.inputFile)}
	case inputEnabled:
		executers = []core.Executer{command2.NewEdit("")}
	}

	return executers
}
