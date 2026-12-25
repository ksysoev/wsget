package macro

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// downloadTimeout is the time limit for a whole macro download, from connecting to reading the last byte.
const downloadTimeout = 30 * time.Second

// macroDirMode is the mode of a macro directory that a download creates, the same one the connect command uses.
const macroDirMode = 0o755

// Download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, path of type string and url of type string as inputs.
// The download stops when ctx is cancelled or when it takes longer than 30 seconds.
// The directory of the file is created when it is missing, but only once the macro is fetched and valid.
// It returns an error if the download fails, the directory or the file cannot be created, the YAML unmarshalling fails, or the macro version is unsupported.
// A cancelled ctx gives an error that wraps context.Canceled, and an expired time limit one that wraps context.DeadlineExceeded.
func Download(ctx context.Context, path, url string) error {
	return download(ctx, path, url, downloadTimeout)
}

// download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, path and url of type string, and timeout of type time.Duration,
// the time limit for the whole request, reading the response body included.
// It creates the directory of path when it is missing, after the macro was fetched and validated.
// It returns an error if ctx is cancelled, the time limit expires, the download fails, the directory or the file
// cannot be created, the YAML unmarshalling fails, or the macro version is unsupported.
func download(ctx context.Context, path, url string, timeout time.Duration) (err error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return fmt.Errorf("fail to download macro: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return newFetchError(ctx, reqCtx, timeout, err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fail to download macro: %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return newFetchError(ctx, reqCtx, timeout, err)
	}

	cfg, err := newConfig(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("fail to download macro: %w", err)
	}

	cfg.SetSource(url)

	if _, err := cfg.CreateRepo(); err != nil {
		return fmt.Errorf("fail to create commands: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), macroDirMode); err != nil {
		return fmt.Errorf("fail to create macro directory: %w", err)
	}

	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("fail to create file: %w", err)
	}

	defer func() {
		if e := file.Close(); err == nil && e != nil {
			err = fmt.Errorf("fail to close file: %w", e)
		}
	}()

	if err := cfg.Write(file); err != nil {
		return fmt.Errorf("fail to write macro: %w", err)
	}

	return nil
}

// newFetchError builds the error for a request or a response body read that failed.
// It takes ctx, the caller's context, reqCtx, the request's context that carries the time limit,
// timeout of type time.Duration, that limit, and err, the failure itself.
// It must not be used for a failure to parse or validate the file: those are not caused by the contexts.
// It returns an error that wraps ctx's error when the caller's context is done, context.DeadlineExceeded
// when only the time limit expired, and err otherwise.
func newFetchError(ctx, reqCtx context.Context, timeout time.Duration, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("fail to download macro: %w", ctxErr)
	}

	if reqCtx.Err() != nil {
		return fmt.Errorf("fail to download macro: timed out after %s: %w", timeout, context.DeadlineExceeded)
	}

	return fmt.Errorf("fail to download macro: %w", err)
}
