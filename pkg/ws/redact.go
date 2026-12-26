package ws

import (
	"errors"
	"net/url"
	"strings"
)

// errInvalidURL is returned instead of the parser's error, which quotes the URL and with it any secrets in it.
var errInvalidURL = errors.New("invalid URL: it must look like wss://example.com/path, with special characters percent-encoded")

// errInvalidRedirect replaces the HTTP client's error for a redirect to an address it cannot use, which quotes that address.
var errInvalidRedirect = errors.New("server redirected to an invalid URL")

// isWebSocketURL reports whether u is an address that a WebSocket handshake can be sent to: it has a host and
// its scheme is ws, wss, http or https.
// The secrets of other addresses can end up in any part: the token of "token:x@example.com" is parsed as the scheme.
func isWebSocketURL(u *url.URL) bool {
	switch u.Scheme {
	case "ws", "wss", "http", "https":
		return u.Host != ""
	default:
		return false
	}
}

// redactURLError removes the secrets of the URL from err, a failure of the WebSocket handshake.
// The HTTP client masks only the password in the URL of its errors. That URL is the one that failed,
// which after a redirect is not the one the user gave.
// It returns err unchanged if there is no *url.Error in it, and errInvalidRedirect if the server redirected to an
// address that cannot be used. Otherwise it returns a *url.Error that keeps the cause and shows only the scheme,
// host and path of the URL: credentials, the query string and the fragment can hold secrets.
func redactURLError(err error) error {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}

	// The client has no error type for this failure, so only its text tells it apart.
	if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header") {
		return errInvalidRedirect
	}

	// The user's own URL is already checked, so an unusable one comes from a redirect.
	u, parseErr := url.Parse(urlErr.URL)
	if parseErr != nil || !isWebSocketURL(u) {
		return errInvalidRedirect
	}

	shown := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}

	return &url.Error{Op: urlErr.Op, URL: shown.String(), Err: urlErr.Err}
}
