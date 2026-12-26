package ws

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// The schemes of WebSocket URLs.
const (
	schemeWS  = "ws"
	schemeWSS = "wss"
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
	case schemeWS, schemeWSS, "http", "https":
		return u.Host != ""
	default:
		return false
	}
}

// urlRecorder is an http.RoundTripper that remembers the URLs of the requests it passed to next, in their order.
// It is not safe for concurrent use: every handshake needs its own.
type urlRecorder struct {
	next http.RoundTripper
	urls []*url.URL
}

// RoundTrip records the URL of req and passes req to the next http.RoundTripper.
// It returns the response and the error of that one unchanged.
func (r *urlRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.urls = append(r.urls, req.URL)

	return r.next.RoundTrip(req)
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

// inStyleOf returns u, the URL of a handshake request, with its scheme in the style of typed, the scheme of the URL that
// the user gave: ws or wss if typed is one of these, and http or https otherwise. The WebSocket library sends the
// handshake to http for ws and to https for wss. It never changes u itself, which belongs to the request.
func inStyleOf(typed string, u *url.URL) *url.URL {
	if typed != schemeWS && typed != schemeWSS {
		return u
	}

	styled := *u
	styled.Scheme = schemeWS

	if isHTTPS(u) {
		styled.Scheme = schemeWSS
	}

	return &styled
}

// redactURLError removes the secrets of the URL from err, a failure of the WebSocket handshake.
// It takes typed, the scheme of the URL that the user gave, and requested, the URLs of the requests of
// the handshake in their order, which is empty if none was sent. The last one is shown. After a redirect it is not the
// one the user gave. The URL in the HTTP client's error is not used: the client masks only the password in it
// and writes the user name decoded, so it may not parse, or parse with a part of the user name as the host.
// It returns err unchanged if there is no *url.Error in it, and errInvalidRedirect if the server redirected to an
// address that cannot be used. Otherwise it returns a *url.Error that keeps the cause and shows the URL as
// shownURL does, with the scheme in the style of typed.
func redactURLError(err error, typed string, requested []*url.URL) error {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}

	if len(requested) == 0 {
		return errInvalidURL
	}

	last, earlier := requested[len(requested)-1], requested[:len(requested)-1]

	// The client has no error type for a redirect address that cannot be parsed, so only its text tells it apart.
	// The user's own URL is already checked, so another unusable one comes from a redirect too.
	if strings.HasPrefix(urlErr.Err.Error(), "failed to parse Location header") || !isWebSocketURL(last) {
		return errInvalidRedirect
	}

	return &url.Error{Op: urlErr.Op, URL: shownURL(inStyleOf(typed, last), earlier...), Err: urlErr.Err}
}
