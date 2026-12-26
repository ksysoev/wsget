package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/ksysoev/wsget/pkg/repo/macro"
	"github.com/spf13/cobra"
)

// createMacroDownloadRunner creates a runner function for executing a macro download command.
// It takes filename of type string which specifies the name of the file to save the macro.
// It returns a function that accepts a Cobra command and its arguments, and executes the macro download logic.
// It returns an error if the macro download command encounters an issue during execution.
func createMacroDownloadRunner(args *flags, filename *string) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, unnamedArgs []string) error {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		return runMacroDownloadCommand(ctx, args, filename, unnamedArgs)
	}
}

// runMacroDownloadCommand downloads a macro configuration file from a given URL and saves it to a specified path.
// It takes ctx of type context.Context, args of type *flags, name of type *string, and unnamedArgs of type []string.
// A name without a .yaml or .yml extension gets .yaml added, because sessions load only files with these extensions.
// Cancelling ctx stops the download; that is an interrupt and not a failure, so it returns nil.
// A file that is saved but cannot be made private to its owner gives a warning on stderr and no error.
// It creates the macro directory in the configuration directory when it is missing, as the connect command does.
// It returns an error if the URL is missing, the name is not a file name, the current user cannot be retrieved, the macro directory or the file creation fails,
// the download takes longer than its time limit, or the macro download encounters an issue such as invalid YAML,
// unsupported macro version or a macro that another file already defines for the same domain.
func runMacroDownloadCommand(ctx context.Context, args *flags, name *string, unnamedArgs []string) error {
	url := unnamedArgs[0]
	if url == "" {
		return fmt.Errorf("macro URL is required")
	}

	fileName, err := macroFileName(*name)
	if err != nil {
		return err
	}

	if args.configDir == "" {
		currentUser, err := user.Current()
		if err != nil {
			return fmt.Errorf("fail to get current user: %s", err)
		}

		args.configDir = filepath.Join(currentUser.HomeDir, defaultConfigDir)
	}

	dir := filepath.Join(args.configDir, macroDir)

	if err := os.MkdirAll(dir, configDirMode); err != nil {
		return fmt.Errorf("failed to create macro directory: %w", err)
	}

	path := filepath.Join(dir, fileName)

	return downloadResult(os.Stderr, macro.Download(ctx, path, url))
}

// downloadResult turns the error of a macro download into the error of the command.
// It takes stderr of type io.Writer, where a warning goes, and err, the error of the download, which can be nil.
// A file that is saved but not private to its owner writes one warning line to stderr and is not a failure,
// and neither is a cancelled download. It returns any other error unchanged.
func downloadResult(stderr io.Writer, err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return nil
	case errors.Is(err, macro.ErrNotPrivate):
		_, _ = fmt.Fprintf(stderr, "Warning: %v\n", err)

		return nil
	default:
		return err
	}
}

// macroFileName returns the file name to save a macro file called name under.
// It adds .yaml to a name that does not end in .yaml or .yml: sessions ignore files with other names.
// It returns an error if name is empty or refers to a directory, such as "..".
func macroFileName(name string) (string, error) {
	name = filepath.Clean(name)

	switch filepath.Base(name) {
	case ".", "..", string(filepath.Separator):
		return "", fmt.Errorf("macro file name is required")
	}

	if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
		return name, nil
	}

	return name + ".yaml", nil
}
