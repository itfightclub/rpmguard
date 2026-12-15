package check

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/itfightclub/rpmguard/internal/source"
)

// Limited returns a transport for metadata downloads that shares c's
// per-host limits (ADR 0003): every request, redirects included, waits for
// its host's token, and the answer slows down or stops the host just like
// the answer to a check does. It never retries.
func (c *HTTPChecker) Limited(next http.RoundTripper) http.RoundTripper {
	return &limitedTransport{c: c, next: next}
}

type limitedTransport struct {
	c    *HTTPChecker
	next http.RoundTripper
}

func (t *limitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c := t.c
	c.init()
	if c.initErr != nil {
		return nil, c.initErr
	}
	b := c.hosts.bucket(req.URL)
	if err := b.wait(req.Context(), c.clock); err != nil {
		if errors.Is(err, ErrHostStopped) {
			err = &causeError{cause: "host " + req.URL.Host + " stopped responding", err: err}
		}
		return nil, fmt.Errorf("%s: %w", source.DisplayURL(req.URL), err)
	}
	resp, err := t.next.RoundTrip(req)
	switch {
	case err != nil:
		if req.Context().Err() == nil { // cancelled: not the host's fault
			b.failure()
		}
		return nil, err
	case resp.StatusCode == http.StatusTooManyRequests:
		pause, _ := c.retryAfter(resp)
		b.throttle(c.clock.Now(), pause)
	case resp.StatusCode >= http.StatusInternalServerError:
		b.failure()
		if pause, ok := c.retryAfter(resp); ok && resp.StatusCode == http.StatusServiceUnavailable {
			b.throttle(c.clock.Now(), pause)
		}
	default:
		b.success()
	}
	return resp, nil
}
