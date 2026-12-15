package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// HTTPSource fetches a repository's files with GET requests under Base.
type HTTPSource struct {
	Base      *url.URL     // the repository root; a missing trailing slash is implied
	Client    *http.Client // required; its Timeout bounds each request
	UserAgent string
	MaxBytes  int64 // cap on any one response body; must be > 0

	// IdleTimeout ends a body that sends no data for this long. 0 means never.
	IdleTimeout time.Duration
}

// Open fetches href relative to Base.
//
// 200 returns the body, capped at MaxBytes. 404 and 410 return an error
// wrapping ErrNotFound. Every other status, and every transport error, is
// "could not fetch" and never wraps ErrNotFound. Redirects follow Client's
// policy (see LimitRedirects).
//
// The request sends Accept-Encoding: identity, so Go's transport doesn't
// silently decompress a response sent with Content-Encoding: gzip: the
// caller gets the bytes the repository's checksum is over.
func (h *HTTPSource) Open(ctx context.Context, href string) (io.ReadCloser, error) {
	switch {
	case h.Base == nil:
		return nil, errors.New("http source: no base URL")
	case h.Client == nil:
		return nil, errors.New("http source: no HTTP client")
	case h.MaxBytes <= 0:
		return nil, fmt.Errorf("http source: size limit must be > 0, got %d", h.MaxBytes)
	}
	u, err := ResolveHref(h.Base, href)
	if err != nil {
		return nil, err
	}
	target := u.String()

	ctx, cancel := context.WithCancel(ctx)
	opened := false
	defer func() {
		if !opened {
			cancel() // otherwise closing the body does
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if h.UserAgent != "" {
		req.Header.Set("User-Agent", h.UserAgent)
	}
	req.Header.Set("Accept-Encoding", "identity")

	//nolint:bodyclose // closed by discard below, or by the caller via limitedBody
	resp, err := h.Client.Do(req) // the error already names the method and URL
	if err != nil {
		return nil, CleanError(err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		discard(resp.Body)
		return nil, fmt.Errorf("GET %s: %w (%s)", target, ErrNotFound, resp.Status)
	default:
		discard(resp.Body)
		return nil, fmt.Errorf("GET %s: unexpected status %s", target, resp.Status)
	}
	if resp.ContentLength > h.MaxBytes {
		discard(resp.Body)
		return nil, fmt.Errorf("GET %s: %d bytes, over the %d-byte limit: %w", target, resp.ContentLength, h.MaxBytes, ErrTooLarge)
	}
	opened = true
	return &limitedBody{rc: newIdleBody(resp.Body, h.IdleTimeout, cancel), remaining: h.MaxBytes, what: "GET " + target}, nil
}

func (h *HTTPSource) String() string {
	if h.Base == nil {
		return "<http source without a base URL>"
	}
	return h.Base.String()
}

// discard reads a little of an unwanted body before closing it, so the
// connection can be reused, without downloading a large error page.
func discard(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 4<<10))
	_ = body.Close()
}

// LimitRedirects is an http.Client.CheckRedirect that follows at most n
// redirects. (The client itself only follows http and https.)
func LimitRedirects(n int) func(*http.Request, []*http.Request) error {
	return func(_ *http.Request, via []*http.Request) error {
		if len(via) > n { // via holds every request so far, the first one included
			return fmt.Errorf("stopped after %d redirects", n)
		}
		return nil
	}
}
