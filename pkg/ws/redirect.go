package ws

import (
	"fmt"
	"net/http"
)

// maxRedirects is the number of requests after which a handshake that is redirected again stops.
// It is the HTTP client's own limit, which does not apply once the client has a custom redirect check.
const maxRedirects = 10

// checkRedirect prepares req, the request that follows a redirect. It takes via, the requests made so far.
// The HTTP client puts the previous URL with its query string in the Referer header: that can hold secrets,
// and the redirect can lead to another host. The header is set back to what the user gave for the first request,
// or removed if the user gave none.
// It returns an error if maxRedirects requests were already made.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}

	req.Header.Del("Referer")

	for _, referer := range via[0].Header.Values("Referer") {
		req.Header.Add("Referer", referer)
	}

	return nil
}
