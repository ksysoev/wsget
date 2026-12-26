package ws

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"golang.org/x/net/idna"
)

// maxRedirects is the number of requests after which a handshake that is redirected again stops.
// It is the HTTP client's own limit, which does not apply once the client has a custom redirect check.
const maxRedirects = 10

// newRedirectCheck creates the redirect check of the HTTP client.
// It takes warnings of type io.Writer, where the names of the headers that are left out go; nil drops the warning.
// The returned function prepares req, the request that follows a redirect. It takes via, the requests made so far,
// and returns an error if maxRedirects requests were already made.
//
// The request gets the headers of the first one. The HTTP client's own choice is not used: it leaves out some of them
// even on the same host, sends custom ones to any host, and puts the previous URL in the Referer header, although its
// query string can hold secrets.
// Once a redirect leaves the first server or its encryption, the headers of the user are left out for the rest of the
// chain, because any of them can hold a secret.
func newRedirectCheck(warnings io.Writer) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}

		leftBefore := false
		for i := 1; i < len(via); i++ {
			leftBefore = leftBefore || leaveReason(via[i-1].URL, via[i].URL) != ""
		}

		reason := leaveReason(via[len(via)-1].URL, req.URL)
		hasLeft := leftBefore || reason != ""

		var dropped []string

		clear(req.Header)

		for name, values := range via[0].Header {
			if hasLeft && !isSentAnywhere(name) {
				dropped = append(dropped, name)

				continue
			}

			req.Header[name] = values
		}

		// The redirect that left the server already gave the warning.
		if !leftBefore && len(dropped) > 0 && warnings != nil {
			sort.Strings(dropped)

			_, _ = fmt.Fprintf(warnings, "Warning: redirected %s, not sending: %s\n", reason, strings.Join(dropped, ", "))
		}

		return nil
	}
}

// leaveReason tells why the headers for from must not be sent to to, the URL it redirects to.
// It returns an empty string if they can be sent: to has the same host name and port, or it is the same host name on
// the default port of wss after the default port of ws. It is never empty for a redirect from wss to ws.
func leaveReason(from, to *url.URL) string {
	wasSecure, isSecure := isHTTPS(from), isHTTPS(to)
	fromPort, toPort := portOf(from), portOf(to)
	isDefaultUpgrade := !wasSecure && isSecure && fromPort == "80" && toPort == "443"

	switch {
	case hostOf(from) != hostOf(to):
		return "to another host"
	case wasSecure && !isSecure:
		return "from wss to ws"
	case fromPort != toPort && !isDefaultUpgrade:
		return "to another port"
	default:
		return ""
	}
}

// hostOf returns the host name of u in the form the HTTP client connects to: in lower case, and an internationalized
// name in ASCII. A server redirects to that form even if the user typed the name with other letters.
func hostOf(u *url.URL) string {
	host := u.Hostname()

	// Not every host is a domain name: an address, for example, is compared as it is.
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}

	return strings.ToLower(host)
}

// portOf returns the port of u, an http or https URL, or the default one of its scheme if it has none.
func portOf(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}

	if isHTTPS(u) {
		return "443"
	}

	return "80"
}

// isHTTPS reports whether u is encrypted. The scheme of a handshake request is https for wss and http for ws.
func isHTTPS(u *url.URL) bool {
	return u.Scheme == "https"
}

// isSentAnywhere reports whether the header name, in its canonical form, is sent to every redirect target: the few
// headers of the user that many servers need and that seldom hold a secret, and those of the WebSocket handshake,
// whose values never come from the user.
func isSentAnywhere(name string) bool {
	switch name {
	case "Referer", "User-Agent", "Origin":
		return true
	case "Connection", "Upgrade", "Sec-Websocket-Key", "Sec-Websocket-Version":
		return true
	default:
		return false
	}
}
