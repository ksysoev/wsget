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
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// downloadTimeout is the time limit for a whole macro download, from connecting to reading the last byte.
const downloadTimeout = 30 * time.Second

// maxDownloadSize is the largest macro file, in bytes, that a download accepts.
const maxDownloadSize = 1 << 20

// maxRedirects is the number of requests after which a download that is redirected again stops.
// It is the HTTP client's own limit, which does not apply once the client has a custom redirect check.
const maxRedirects = 10

const (
	// macroFileMode is the mode of a macro file that is created: only its owner can read and write it.
	macroFileMode = 0o600

	// othersPermMask is the permission bits of the group and of other users.
	othersPermMask = 0o077
)

// ErrNotPrivate is returned when a macro file was downloaded and saved, but other users may still have access to it.
var ErrNotPrivate = errors.New("macro file is saved, but its permissions cannot be restricted to its owner")

// errInvalidURL is returned instead of the parser's error, which quotes the URL and with it any secrets in it.
var errInvalidURL = errors.New("invalid URL: it must look like https://example.com/macro.yaml, with special characters percent-encoded")

// errInvalidRedirect replaces the HTTP client's error for a redirect to an address it cannot use, which quotes that address.
var errInvalidRedirect = errors.New("server redirected to an invalid URL")

// errInsecureRedirect is returned for a redirect that would continue an encrypted download without encryption.
var errInsecureRedirect = errors.New("refused a redirect that leads from https to http")

// Download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, path of type string and rawURL of type string as inputs.
// The download stops when ctx is cancelled or when it takes longer than 30 seconds.
// The saved file is private to its owner, and it records the URL without credentials, query string and fragment.
// An existing file at the given path is replaced.
// If an existing file or the file system does not allow that restriction, the file is saved all the same
// and the returned error wraps ErrNotPrivate.
// It returns an error if the download fails, the file is larger than 1 MiB, the file cannot be created, the YAML unmarshalling fails, the macro version is unsupported,
// or another macro file in the same directory already defines one of the macros for the same domain. Nothing is saved then.
// A redirect from https to http is refused with an error, because others on the network could then read or replace the file.
// A server that the download is redirected to does not learn the URL that redirected to it.
// Its errors show a URL only without credentials, query string and fragment, because these can hold secrets.
// A path that contains an @ is shown as *** up to its last @, because it can hold credentials too.
// If the query string or the fragment contains an @, the whole path is shown as ***, for the same reason.
// The same holds if the query string or the fragment of an earlier address in a chain of redirects contains an @.
// A cancelled ctx gives an error that wraps context.Canceled, and an expired time limit one that wraps context.DeadlineExceeded.
func Download(ctx context.Context, path, rawURL string) error {
	return download(ctx, path, rawURL, downloadTimeout)
}

// download downloads a macro configuration file from the specified URL and saves it to the given file path.
// It takes ctx of type context.Context, path and rawURL of type string, and timeout of type time.Duration,
// the time limit for the whole request, reading the response body included.
// It reads at most maxDownloadSize bytes of the response body, plus one to detect a larger file.
// It returns an error if ctx is cancelled, the time limit expires, the download fails, the file is larger than
// maxDownloadSize, the file cannot be created, the YAML unmarshalling fails, the macro version is unsupported,
// or another macro file in the same directory already defines one of the macros for the same domain.
// An error that wraps ErrNotPrivate means the file was saved, but is not restricted to its owner.
func download(ctx context.Context, path, rawURL string, timeout time.Duration) error {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, http.NoBody)
	if err != nil || !isHTTPURL(req.URL) {
		return fmt.Errorf("fail to download macro: %w", errInvalidURL)
	}

	// The addresses used so far: the user's, and after it the one that each redirect leads to, even if that redirect is
	// refused. The last one is in use.
	visited := []*url.URL{req.URL}
	client := &http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		visited = append(visited, next.URL)

		return checkRedirect(next, via)
	}}

	resp, err := client.Do(req)
	if err != nil {
		return newFetchError(ctx, reqCtx, timeout, visited, err)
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
		return newFetchError(ctx, reqCtx, timeout, visited, err)
	}

	if len(body) > maxDownloadSize {
		return newTooLargeError()
	}

	cfg, err := newConfig(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("fail to download macro: %w", err)
	}

	cfg.SetSource(sourceURL(req.URL))

	repo, err := cfg.CreateRepo()
	if err != nil {
		return fmt.Errorf("fail to create commands: %w", err)
	}

	if err := checkDuplicates(path, repo); err != nil {
		return fmt.Errorf("fail to save macro: %w", err)
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, macroFileMode)
	if err != nil {
		return fmt.Errorf("fail to create file: %w", err)
	}

	return saveConfig(file, cfg)
}

// checkRedirect prepares req, the request that follows a redirect. It takes via, the requests made so far.
// It removes the Referer header, in which the HTTP client puts the previous URL with its query string:
// that can hold secrets, and the redirect can lead to another host.
// It returns errInsecureRedirect if the redirect leads from https to http, at any step of a chain of redirects,
// and an error if maxRedirects requests were already made. The request is not sent then.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme == "http" {
		return errInsecureRedirect
	}

	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}

	req.Header.Del("Referer")

	return nil
}

// checkDuplicates checks that the macros of repo can be saved to path next to the other macro files of its directory.
// Sessions refuse to start when two files define the same macro for their host.
// The file at path itself is not checked, because it is replaced. A duplicate that it already has with another file
// is accepted, so that a file in use can always be updated. A file that cannot be loaded is skipped:
// sessions already report it, and it must not prevent a download.
// It returns an error if the directory cannot be read or another file defines one of the macros for the same domain.
func checkDuplicates(path string, repo *Repo) error {
	dir := filepath.Dir(path)

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("fail to read macro directory: %w", err)
	}

	// A missing file leaves target nil, which is not the same file as any entry.
	target, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("fail to check macro file: %w", err)
	}

	replaced := loadReplaced(path)

	for _, entry := range entries {
		if !isMacroFile(entry) {
			continue
		}

		// The names are not compared: on a case-insensitive file system different names can be the same file.
		if info, err := entry.Info(); err != nil || os.SameFile(target, info) {
			continue
		}

		other, err := LoadFromFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}

		if name, host, ok := repo.findDuplicate(other, replaced); ok {
			return fmt.Errorf("macro %q is already defined for %q in file %q", name, host, entry.Name())
		}
	}

	return nil
}

// loadReplaced returns the macros of the file at path that a download is about to replace.
// It returns an empty Repo if there is no such file or it cannot be loaded. Only a regular file is read:
// path can be a symbolic link to a device, and reading that can block.
func loadReplaced(path string) *Repo {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return New(nil)
	}

	repo, err := LoadFromFile(path)
	if err != nil {
		return New(nil)
	}

	return repo
}

// isHTTPURL reports whether u is an http or https address with a host.
// Other addresses cannot be downloaded, and their secrets can end up in any part: the token
// of "token:x@example.com" is parsed as the scheme.
func isHTTPURL(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// sourceURL returns the address to record as the source of a macro file downloaded from u.
// It keeps only the scheme, host and path: credentials, the query string and the fragment can hold secrets.
func sourceURL(u *url.URL) string {
	source := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}

	return source.String()
}

// shownURL returns the address to show for u in an error: its scheme, host and path.
// Credentials, the query string and the fragment can hold secrets.
// If the path contains an @, everything between its first slash and its last @ is shown as ***: when a user name or
// token has an unescaped slash, the text before the slash is parsed as the host, and the rest of the credentials as
// the path. Valid paths can contain an @ too, and the two cannot be told apart. A percent-encoded @ does not count.
// If the query string or the fragment contains an @, the whole path is shown as ***, unless it is empty or only a slash:
// such credentials can also have an unescaped ? or # after the slash, and then the path ends inside them.
// The same holds if one of earlier, the addresses that redirected to u, has such a query string or fragment: a redirect
// can drop them and keep the path. An @ in the path of an earlier address does not count.
func shownURL(u *url.URL, earlier ...*url.URL) string {
	origin := url.URL{Scheme: u.Scheme, Host: u.Host}
	path := u.EscapedPath()

	if hasAtAfterPath(u) || slices.ContainsFunc(earlier, hasAtAfterPath) {
		if path != "" && path != "/" {
			path = "/***"
		}
	} else if i := strings.LastIndex(path, "@"); i >= 0 {
		path = "/***" + path[i:]
	}

	return origin.String() + path
}

// hasAtAfterPath reports whether the query string or the fragment of u contains an @. A percent-encoded @ does not count.
func hasAtAfterPath(u *url.URL) bool {
	return strings.Contains(u.RawQuery, "@") || strings.Contains(u.EscapedFragment(), "@")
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
// timeout of type time.Duration, that limit, visited, the addresses used so far as redactURLError takes them,
// and err, the failure itself.
// It must not be used for a failure to parse or validate the file: those are not caused by the contexts.
// It returns an error that wraps ctx's error when the caller's context is done, context.DeadlineExceeded
// when only the time limit expired, and err without the secrets of its URL otherwise.
func newFetchError(ctx, reqCtx context.Context, timeout time.Duration, visited []*url.URL, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("fail to download macro: %w", ctxErr)
	}

	if reqCtx.Err() != nil {
		return fmt.Errorf("fail to download macro: timed out after %s: %w", timeout, context.DeadlineExceeded)
	}

	return fmt.Errorf("fail to download macro: %w", redactURLError(err, visited))
}

// redactURLError removes the secrets of the URL from err, a failure of the HTTP client.
// It takes visited, the addresses used so far in their order: the user's, which is always there, and those that redirects
// led to. The last one was in use when it failed.
// The URL in the client's error is not used: the client masks only the password in it and writes the user name decoded,
// so it may not parse, or parse with a part of the user name as the host.
// It returns err unchanged if it is not a *url.Error, errInvalidRedirect if the server redirected to an address
// that cannot be used, and otherwise a *url.Error that keeps the cause and shows the last address as shownURL does.
func redactURLError(err error, visited []*url.URL) error {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}

	current, earlier := visited[len(visited)-1], visited[:len(visited)-1]

	// The client has no error type for a redirect address that cannot be parsed, so only its text tells it apart.
	// The user's own URL is already checked, so another unusable one comes from a redirect too.
	if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header") || !isHTTPURL(current) {
		return errInvalidRedirect
	}

	return &url.Error{Op: urlErr.Op, URL: shownURL(current, earlier...), Err: urlErr.Err}
}
