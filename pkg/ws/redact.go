package ws

import (
	"errors"
	"net/http"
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

// urlRecorder is an http.RoundTripper that remembers the URL of the last request it passed to next.
// It is not safe for concurrent use: every handshake needs its own.
type urlRecorder struct {
	next http.RoundTripper
	last *url.URL
}

// RoundTrip records the URL of req and passes req to the next http.RoundTripper.
// It returns the response and the error of that one unchanged.
func (r *urlRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.last = req.URL

	return r.next.RoundTrip(req)
}

// redactURLError removes the secrets of the URL from err, a failure of the WebSocket handshake.
// It takes requested, the URL of the last request of the handshake, or nil if none was sent. After a redirect it is
// not the one the user gave. The URL in the HTTP client's error is not used: the client masks only the password in it
// and writes the user name decoded, so it may not parse, or parse with a part of the user name as the host.
// It returns err unchanged if there is no *url.Error in it, and errInvalidRedirect if the server redirected to an
// address that cannot be used. Otherwise it returns a *url.Error that keeps the cause and shows only the scheme,
// host and path of the URL: credentials, the query string and the fragment can hold secrets.
func redactURLError(err error, requested *url.URL) error {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}

	if requested == nil {
		return errInvalidURL
	}

	// The client has no error type for a redirect address that cannot be parsed, so only its text tells it apart.
	// The user's own URL is already checked, so another unusable one comes from a redirect too.
	if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header") || !isWebSocketURL(requested) {
		return errInvalidRedirect
	}

	shown := url.URL{Scheme: requested.Scheme, Host: requested.Host, Path: requested.Path, RawPath: requested.RawPath}

	return &url.Error{Op: urlErr.Op, URL: shown.String(), Err: urlErr.Err}
}
