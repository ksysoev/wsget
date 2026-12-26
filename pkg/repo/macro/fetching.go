package macro

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"time"
)

// downloadTimeout is the time limit for a whole macro download, from connecting to reading the last byte.
const downloadTimeout = 30 * time.Second

// maxDownloadSize is the largest macro file, in bytes, that a download accepts.
const maxDownloadSize = 1 << 20

const (
	// macroFileMode is the mode of a macro file that is created: only its owner can read and write it.
	macroFileMode = 0o600

	// othersPermMask is the permission bits of the group and of other users.
	othersPermMask = 0o077
)

// ErrNotPrivate is returned when a macro file was downloaded and saved, but other users may still have access to it.
var ErrNotPrivate = errors.New("macro file is saved, but its permissions cannot be restricted to its owner")

// Download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, filepath of type string and rawURL of type string as inputs.
// The download stops when ctx is cancelled or when it takes longer than 30 seconds.
// The saved file is private to its owner, and it records the URL without credentials, query string and fragment.
// If an existing file or the file system does not allow that restriction, the file is saved all the same
// and the returned error wraps ErrNotPrivate.
// It returns an error if the download fails, the file is larger than 1 MiB, the file cannot be created, the YAML unmarshalling fails, or the macro version is unsupported.
// A cancelled ctx gives an error that wraps context.Canceled, and an expired time limit one that wraps context.DeadlineExceeded.
func Download(ctx context.Context, filepath, rawURL string) error {
	return download(ctx, filepath, rawURL, downloadTimeout)
}

// download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, filepath and rawURL of type string, and timeout of type time.Duration,
// the time limit for the whole request, reading the response body included.
// It reads at most maxDownloadSize bytes of the response body, plus one to detect a larger file.
// It returns an error if ctx is cancelled, the time limit expires, the download fails, the file is larger than
// maxDownloadSize, the file cannot be created, the YAML unmarshalling fails, or the macro version is unsupported.
// An error that wraps ErrNotPrivate means the file was saved, but is not restricted to its owner.
func download(ctx context.Context, filepath, rawURL string, timeout time.Duration) error {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, http.NoBody)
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

	cfg.SetSource(sourceURL(req.URL))

	if _, err := cfg.CreateRepo(); err != nil {
		return fmt.Errorf("fail to create commands: %w", err)
	}

	file, err := os.OpenFile(filepath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, macroFileMode)
	if err != nil {
		return fmt.Errorf("fail to create file: %w", err)
	}

	return saveConfig(file, cfg)
}

// sourceURL returns the address to record as the source of a macro file downloaded from u.
// It keeps only the scheme, host and path: credentials, the query string and the fragment can hold secrets.
func sourceURL(u *url.URL) string {
	source := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}

	return source.String()
}

// modeFile is an open file whose mode can be read and changed.
type modeFile interface {
	Stat() (os.FileInfo, error)
	Chmod(mode os.FileMode) error
}

// saveConfig restricts the permissions of the open, empty file f to its owner, writes cfg to it and closes it.
// The permissions are changed before anything is written. The config is written even when that fails.
// It returns an error if writing or closing fails, and otherwise one that wraps ErrNotPrivate
// if the permissions cannot be restricted.
func saveConfig(f interface {
	modeFile
	io.WriteCloser
}, cfg *config) error {
	restrictErr := restrictToOwner(f)

	if err := cfg.Write(f); err != nil {
		_ = f.Close()

		return fmt.Errorf("fail to write macro: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("fail to close file: %w", err)
	}

	if restrictErr != nil {
		return fmt.Errorf("%w: %w", ErrNotPrivate, restrictErr)
	}

	return nil
}

// restrictToOwner removes the permissions of the group and of other users from the open file f.
// The owner's permissions are kept. Only a regular file is changed: a macro file can be a symbolic link
// to a device, whose mode must stay as it is. A link to a regular file is followed.
// It does nothing on Windows, where these permission bits do not control access.
// It returns an error if the file's mode cannot be read or changed.
func restrictToOwner(f modeFile) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	info, err := f.Stat()
	if err != nil {
		return err
	}

	perm := info.Mode().Perm()
	if !info.Mode().IsRegular() || perm&othersPermMask == 0 {
		return nil
	}

	return f.Chmod(perm &^ othersPermMask)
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
