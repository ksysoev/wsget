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
	"github.com/ksysoev/wsget/pkg/repo/history"
	"github.com/ksysoev/wsget/pkg/repo/macro"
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
)

// createConnectRunner creates a runner function for the connect command.
// It takes a single parameter args of type *flags.
// It returns a function that takes a *cobra.Command and a slice of strings, and returns an error.
// The returned function calls runConnectCmd with the provided command, args, and unnamedArgs.
// It returns an error if runConnectCmd encounters any issues.
func createConnectRunner(args *flags) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, unnamedArgs []string) error {
		return runConnectCmd(cmd.Context(), args, unnamedArgs)
	}
}

// runConnectCmd establishes a WebSocket connection and starts a CLI client session.
// It takes ctx of type context.Context, args of type *flags, and unnamedArgs of type []string.
// It returns an error if the WebSocket connection cannot be established, the CLI cannot be started, or the client fails to run.
// It returns nil if the client is interrupted gracefully.
func runConnectCmd(ctx context.Context, args *flags, unnamedArgs []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	wsURL := unnamedArgs[0]

	if err := validateArgs(wsURL, args); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}

	wsOpts := &ws.Options{
		SkipSSLVerification: args.insecure,
		Headers:             args.headers,
		UserAgent:           "wsget/" + args.version,
		MaxMessageSize:      args.maxMsgSize,
		Timeout:             time.Duration(args.timeout) * time.Second,
	}

	if args.verbose {
		wsOpts.Output = os.Stdout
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

	editor := edit.NewMultiMode(os.Stdout, reqHistory, cmdHistory, binHistory)

	client := core.NewCLI(cmdFactory, wsConn, os.Stdout, editor, formater.NewFormat())

	inputEnabled := !args.noInput && isatty.IsTerminal(os.Stdin.Fd())
	uiInteractive := inputEnabled && isatty.IsTerminal(os.Stdout.Fd())

	opts, err := initRunOptions(args, inputEnabled, uiInteractive)
	if err != nil {
		return fmt.Errorf("failed to initialize run options: %w", err)
	}

	eg, ctx := errgroup.WithContext(ctx)

	if inputEnabled {
		keyboard := input.NewKeyboard(client)
		defer keyboard.Close()

		eg.Go(func() error {
			if err := keyboard.Run(ctx); err != nil {
				return fmt.Errorf("keyboard input failed: %w", err)
			}

			return nil
		})
	}

	// connErr is written by the connection goroutine and read only after eg.Wait returns.
	var connErr error

	eg.Go(func() error {
		if err := wsConn.Connect(ctx); err != nil {
			connErr = fmt.Errorf("websocket connection failed: %w", err)

			return connErr
		}

		return nil
	})

	eg.Go(func() error {
		select {
		case <-ctx.Done():
			return nil
		case <-wsConn.Ready():
		}

		if err := client.Run(ctx, *opts); err != nil {
			return fmt.Errorf("CLI run failed: %w", err)
		}

		return nil
	})

	reportRunError(os.Stderr, sessionError(eg.Wait(), connErr))

	return nil
}

// sessionError picks the error that explains why a session ended.
// It takes runErr of type error, the first error of the session's goroutines, and connErr of type error,
// the error the connection ended with.
// It returns connErr if the server closed the connection normally, and runErr otherwise. A command that was
// writing when the server closed can fail first, and its error would hide the normal close behind it.
func sessionError(runErr, connErr error) error {
	if errors.Is(connErr, ws.ErrNormalClosure) {
		return connErr
	}

	return runErr
}

// reportRunError reports how a session ended.
// It takes stderr of type io.Writer, where the report goes, and err of type error, the result of the session.
// A session that ended without an error, or was cancelled or interrupted by the user, writes nothing.
// A normal close by the server writes one neutral notice. Any other error writes one "Error: ..." line.
// The error is not returned, so it does not change the exit code.
func reportRunError(stderr io.Writer, err error) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, core.ErrInterrupted) {
		return
	}

	if errors.Is(err, ws.ErrNormalClosure) {
		_, _ = fmt.Fprintln(stderr, "Connection closed by the server")

		return
	}

	_, _ = fmt.Fprintln(stderr, "Error:", err)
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
// It returns a pointer to cli.RunOptions and an error.
// It returns an error if it fails to open the specified output file.
func initRunOptions(args *flags, inputEnabled, interactive bool) (opts *core.RunOptions, err error) {
	opts = &core.RunOptions{
		Interactive: interactive,
	}

	if args.outputFile != "" {
		if opts.OutputFile, err = os.Create(args.outputFile); err != nil {
			return nil, fmt.Errorf("fail to open output file: %w", err)
		}
	}

	opts.Commands = createCommands(args, inputEnabled)

	return opts, nil
}

// createCommands generates a slice of core.Executer based on the provided flags.
// It takes args of type *flags, which contains the command-line arguments, and inputEnabled,
// which tells whether keyboard input is read.
// It returns a slice of core.Executer, which represents the sequence of commands to be executed.
// If args.request is not empty, it creates a Send command and optionally adds WaitForResp and Exit commands if args.waitResponse is non-negative.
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
			executers = append(
				executers,
				command2.NewWaitForResp(time.Duration(args.waitResponse)*time.Second),
				command2.NewExit(),
			)
		}
	case args.inputFile != "":
		executers = []core.Executer{command2.NewInputFileCommand(args.inputFile)}
	case inputEnabled:
		executers = []core.Executer{command2.NewEdit("")}
	}

	return executers
}
