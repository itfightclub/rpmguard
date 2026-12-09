package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"

	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/source"
)

// maxRedirects is the most redirects one check follows (Go's default is 10).
const maxRedirects = 5

// HTTPChecker checks package files with HTTP HEAD requests under BaseURL.
type HTTPChecker struct {
	BaseURL   *url.URL     // repository root
	Client    *http.Client // required; set a Timeout. Its CheckRedirect is replaced (see Check).
	UserAgent string

	// Rate is the most requests per second sent to any one host, counting
	// redirect hops against the host they go to (ADR 0003). 0 means
	// DefaultRate; math.Inf(1) turns the limit off; negative is an error.
	Rate float64

	clock clock // nil means real time; tests use a fake

	once    sync.Once
	hosts   *hosts
	initErr error
}

// DefaultRate is the default per-host limit, in requests per second.
const DefaultRate = 10.0

func (c *HTTPChecker) init() {
	c.once.Do(func() {
		if c.clock == nil {
			c.clock = realClock{}
		}
		rate, err := checkRate(c.Rate)
		c.hosts, c.initErr = &hosts{rate: rate, m: map[string]*bucket{}}, err
	})
}

// Check sends HEAD for pkg and classifies the response:
//
//   - 200: OK or SizeMismatch by Content-Length; SizeUnknown if the server
//     sends none or the metadata has no <size>.
//   - 404, 410: Missing.
//   - anything else (401, 403, 405, 429, 5xx, other 2xx and 3xx), and every
//     transport error or timeout: Error.
//
// The href must pass source.ParseHref; a package's xml:base, if set, replaces
// BaseURL and must be an absolute http(s) URL (plan D4). Redirects to any
// http(s) host are followed, at most maxRedirects of them (author's decision,
// M4). The request asks for Accept-Encoding: identity, so a server that
// compresses on the fly can't report a compressed length.
func (c *HTTPChecker) Check(ctx context.Context, pkg repo.Package) Result {
	res := Result{Package: pkg, Size: -1}
	fail := func(err error) Result {
		res.Status, res.Err = Error, err
		return res
	}
	c.init()
	switch {
	case c.initErr != nil:
		return fail(c.initErr)
	case c.Client == nil:
		return fail(errors.New("http checker: no HTTP client"))
	case c.BaseURL == nil:
		return fail(errors.New("http checker: no base URL"))
	}
	target, err := c.target(pkg)
	if err != nil {
		return fail(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target.String(), nil)
	if err != nil {
		return fail(err)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	req.Header.Set("Accept-Encoding", "identity")

	if err := c.hosts.bucket(target.Host).wait(ctx, c.clock); err != nil {
		return fail(fmt.Errorf("waiting to send HEAD %s: %w", target, err))
	}
	client := *c.Client // copy: don't change the caller's client
	client.CheckRedirect = c.checkRedirect
	resp, err := client.Do(req) // the error names the method and URL
	if err != nil {
		return fail(err)
	}
	// A HEAD response has no body, but closing it (after draining any stray
	// bytes) lets the connection be reused.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		res.Status = Missing
		return res
	default:
		return fail(fmt.Errorf("HEAD %s: unexpected status %s", resp.Request.URL, resp.Status))
	}

	res.Size = resp.ContentLength // -1 if the server sent none
	switch {
	case res.Size < 0 || pkg.Size < 0:
		res.Status = SizeUnknown
	case res.Size != pkg.Size:
		res.Status = SizeMismatch
	default:
		res.Status = OK
	}
	return res
}

// target is the URL to check: pkg.Path under xml:base if set, else BaseURL.
func (c *HTTPChecker) target(pkg repo.Package) (*url.URL, error) {
	base := c.BaseURL
	if pkg.Base != "" {
		b, err := url.Parse(pkg.Base)
		if err != nil || (b.Scheme != "http" && b.Scheme != "https") || b.Host == "" || b.User != nil {
			return nil, fmt.Errorf("location has xml:base %q: want an absolute http or https URL without credentials", pkg.Base)
		}
		base = b
	}
	return source.ResolveHref(base, pkg.Path)
}

// checkRedirect allows up to maxRedirects hops, each one waiting for a
// token from the host it goes to. Go itself refuses redirects to schemes
// other than http and https.
func (c *HTTPChecker) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return c.hosts.bucket(req.URL.Host).wait(req.Context(), c.clock)
}
