package macro

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// downloadTimeout is the time limit for a whole macro download, from connecting to reading the last byte.
const downloadTimeout = 30 * time.Second

// maxDownloadSize is the largest macro file, in bytes, that a download accepts.
const maxDownloadSize = 1 << 20

// Download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, filepath of type string and url of type string as inputs.
// The download stops when ctx is cancelled or when it takes longer than 30 seconds.
// It returns an error if the download fails, the file is larger than 1 MiB, the file cannot be created, the YAML unmarshalling fails, or the macro version is unsupported.
// A cancelled ctx gives an error that wraps context.Canceled, and an expired time limit one that wraps context.DeadlineExceeded.
func Download(ctx context.Context, filepath, url string) error {
	return download(ctx, filepath, url, downloadTimeout)
}

// download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, filepath and url of type string, and timeout of type time.Duration,
// the time limit for the whole request, reading the response body included.
// It reads at most maxDownloadSize bytes of the response body, plus one to detect a larger file.
// It returns an error if ctx is cancelled, the time limit expires, the download fails, the file is larger than
// maxDownloadSize, the file cannot be created, the YAML unmarshalling fails, or the macro version is unsupported.
func download(ctx context.Context, filepath, url string, timeout time.Duration) (err error) {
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

	if resp.ContentLength > maxDownloadSize {
		return newTooLargeError()
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadSize+1))
	if err != nil {
		return newFetchError(ctx, reqCtx, timeout, err)
	}

	if len(body) > maxDownloadSize {
		return newTooLargeError()
	}

	cfg, err := newConfig(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("fail to download macro: %w", err)
	}

	cfg.SetSource(url)

	if _, err := cfg.CreateRepo(); err != nil {
		return fmt.Errorf("fail to create commands: %w", err)
	}

	file, err := os.Create(filepath)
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

// newTooLargeError builds the error for a macro file that is larger than maxDownloadSize.
func newTooLargeError() error {
	return fmt.Errorf("fail to download macro: file is larger than %d bytes", maxDownloadSize)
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
