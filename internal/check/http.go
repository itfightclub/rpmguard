package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/source"
)

const (
	// DefaultMaxRedirects is dnf's limit (librepo sets CURLOPT_MAXREDIRS to 6).
	DefaultMaxRedirects = 6
	// DefaultRetries is lower than dnf's 10, to go easy on servers in trouble.
	DefaultRetries = 1
)

// HTTPChecker checks package files with HTTP HEAD requests under BaseURL.
type HTTPChecker struct {
	BaseURL   *url.URL     // repository root
	Client    *http.Client // required; set a Timeout. Its CheckRedirect is replaced (see Check).
	UserAgent string

	// Rate is the most requests per second sent to any one host, counting
	// redirect hops against the host they go to (ADR 0003). 0 means
	// DefaultRate; math.Inf(1) turns the limit off; negative is an error.
	Rate float64

	// MaxRedirects is the most redirects one check follows. 0 means
	// DefaultMaxRedirects, negative means none.
	MaxRedirects int

	// Retries is how often a check is repeated after a timeout or 5xx. 0
	// means DefaultRetries, negative means never.
	Retries int

	clock  clock          // nil means real time; tests use a fake
	jitter func() float64 // backoff multiplier; nil means random in [0.5, 1.5)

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
		c.hosts, c.initErr = &hosts{rate: rate, m: map[string]*bucket{}, limits: map[string]*limiter{}}, err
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
// http(s) host are followed, at most MaxRedirects of them (author's decision,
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

	retries := orDefault(c.Retries, DefaultRetries)
	throttled := false // the host asked us to wait once already
	for attempt := 0; ; attempt++ {
		resp, last, err := c.follow(ctx, target) //nolint:bodyclose // head closes every body before returning
		res.URL, res.Redirected = source.DisplayURL(last), last.String() != target.String()
		if ctx.Err() != nil {
			// Cancelled (Ctrl-C, or the run ended): not the host's fault, no retry.
			// ctx.Err(), not context.Cause: a signal's cause isn't Canceled.
			return fail(fmt.Errorf("HEAD %s: %w", target, ctx.Err()))
		}
		var retry time.Duration // how long to wait before the next retry
		if err != nil {
			if errors.Is(err, ErrHostStopped) || errors.Is(err, errBadRedirect) {
				return fail(err) // not this host's failure
			}
			if attempt < countedAttempts {
				c.hosts.bucket(last).failure()
			}
			if !isTimeout(err) || attempt >= retries {
				return fail(err)
			}
			retry = c.backoff(attempt)
		} else {
			b := c.hosts.bucket(resp.Request.URL) // the host that answered, after redirects
			code := resp.StatusCode
			switch {
			case code == http.StatusTooManyRequests:
				pause, _ := c.retryAfter(resp)
				b.throttle(c.clock.Now(), pause)
				return fail(statusError(resp))
			case code >= 500:
				if attempt < countedAttempts {
					b.failure()
				}
				if attempt >= retries {
					return fail(statusError(resp))
				}
				retry = c.backoff(attempt)
				if pause, ok := c.retryAfter(resp); ok && code == http.StatusServiceUnavailable {
					b.throttle(c.clock.Now(), pause)
					if throttled { // still not ready: don't keep pausing the host for one package
						return fail(statusError(resp))
					}
					throttled = true
					retry = 0 // the host's pause is the wait
				}
			default:
				b.success()
				return c.classify(res, resp)
			}
		}
		if err := c.clock.Sleep(ctx, retry); err != nil {
			return fail(fmt.Errorf("HEAD %s: waiting to retry: %w", target, err))
		}
	}
}

// errBadRedirect marks a redirect that is a setup problem (a loop, too many
// hops, no usable Location, another scheme), not a failure of the host.
var errBadRedirect = errors.New("bad redirect")

func badRedirect(format string, args ...any) error {
	return &causeError{cause: errBadRedirect.Error(), err: fmt.Errorf(format, args...)}
}

// follow sends HEAD for target and follows redirects (301, 302, 303, 307,
// 308) itself, up to MaxRedirects hops, to any http(s) host. Each hop is its
// own request: it waits for its host's token outside the client timeout,
// gets the full Client.Timeout, and a host that answers with a redirect is
// credited with a success. last is the final URL: the one that answered, or
// on error the one that failed.
func (c *HTTPChecker) follow(ctx context.Context, target *url.URL) (resp *http.Response, last *url.URL, err error) {
	u := target
	for hop := 0; ; hop++ {
		resp, err := c.head(ctx, u)
		if err != nil {
			return nil, u, err
		}
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
			http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		default:
			return resp, u, nil
		}
		next, lerr := resp.Location()
		switch {
		case lerr != nil:
			return nil, u, badRedirect("HEAD %s: %w: %s without a usable Location", source.DisplayURL(u), errBadRedirect, resp.Status)
		case next.Scheme != "http" && next.Scheme != "https":
			return nil, u, badRedirect("HEAD %s: %w to %s: only http and https are followed", source.DisplayURL(u), errBadRedirect, source.DisplayURL(next))
		case hop >= orDefault(c.MaxRedirects, DefaultMaxRedirects):
			return nil, u, badRedirect("HEAD %s: %w: stopped after %d redirects", target, errBadRedirect, hop)
		}
		c.hosts.bucket(u).success() // it answered, sensibly
		u = next
	}
}

// head sends one HEAD request for target, after waiting for the host's
// token, and closes the (empty) body. It doesn't follow redirects.
func (c *HTTPChecker) head(ctx context.Context, target *url.URL) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target.String(), nil)
	if err != nil {
		return nil, err
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	req.Header.Set("Accept-Encoding", "identity")
	if err := c.hosts.bucket(target).wait(ctx, c.clock); err != nil {
		err = fmt.Errorf("HEAD %s: %w", source.DisplayURL(target), err)
		if errors.Is(err, ErrHostStopped) {
			err = &causeError{cause: "host " + target.Host + " stopped responding", err: err}
		}
		return nil, err
	}
	client := *c.Client // copy: don't change the caller's client
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // follow handles redirects, one hop at a time
	}
	resp, err := client.Do(req) // the error names the method and URL
	if err != nil {
		return nil, source.CleanError(err)
	}
	// A HEAD response has no body, but closing it (after draining any stray
	// bytes) lets the connection be reused.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()
	return resp, nil
}

// classify turns a definite answer (anything but 429 and 5xx) into a Result.
func (c *HTTPChecker) classify(res Result, resp *http.Response) Result {
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		res.Status = Missing
		return res
	default:
		res.Status, res.Err = Error, statusError(resp)
		return res
	}
	res.Size = resp.ContentLength // -1 if the server sent none
	switch {
	case res.Size < 0 || res.Package.Size < 0:
		res.Status = SizeUnknown
	case res.Size != res.Package.Size:
		res.Status = SizeMismatch
	default:
		res.Status = OK
	}
	return res
}

func statusError(resp *http.Response) error {
	return &causeError{
		// Our own text for the code: the server's could differ per answer.
		cause: strings.TrimSpace(fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))),
		err:   fmt.Errorf("HEAD %s: unexpected status %s", source.DisplayURL(resp.Request.URL), resp.Status),
	}
}

// Hosts lists every host:port a request was meant for so far, sorted,
// including hosts that only redirected elsewhere.
func (c *HTTPChecker) Hosts() []string {
	c.init()
	c.hosts.mu.Lock()
	defer c.hosts.mu.Unlock()
	return slices.Sorted(maps.Keys(c.hosts.m))
}

// retryAfter reads Retry-After (seconds or an HTTP date), capped at
// maxPause. ok is false if it is missing or unreadable; the pause is then
// defaultPause.
func (c *HTTPChecker) retryAfter(resp *http.Response) (pause time.Duration, ok bool) {
	v := resp.Header.Get("Retry-After")
	if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
		// Cap before multiplying: a huge value would overflow to a
		// negative Duration and cancel the pause.
		pause, ok = time.Duration(min(secs, int(maxPause/time.Second)))*time.Second, true
	} else if t, err := http.ParseTime(v); err == nil {
		pause, ok = max(0, t.Sub(c.clock.Now())), true
	} else {
		return defaultPause, false
	}
	return min(pause, maxPause), ok
}

// backoff is the wait before the next retry: retryBackoff, doubled for each
// attempt up to maxBackoff, times a jitter in [0.5, 1.5), so workers that
// failed together don't retry together.
func (c *HTTPChecker) backoff(attempt int) time.Duration {
	j := 0.5 + rand.Float64() //nolint:gosec // jitter, not security
	if c.jitter != nil {
		j = c.jitter()
	}
	return time.Duration(float64(min(retryBackoff<<attempt, maxBackoff)) * j)
}

// isTimeout reports a timeout from the client or the network (not a
// cancelled context, which Check handles first).
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// target is the URL to check: pkg.Path under xml:base if set, else BaseURL.
func (c *HTTPChecker) target(pkg repo.Package) (*url.URL, error) {
	base := c.BaseURL
	if pkg.Base != "" {
		b, err := source.ParseBase(pkg.Base)
		if err != nil {
			return nil, &causeError{cause: "unusable xml:base", err: err}
		}
		base = b
	}
	return source.ResolveHref(base, pkg.Path)
}

// orDefault reads a setting where 0 means def and negative means none.
func orDefault(n, def int) int {
	switch {
	case n == 0:
		return def
	case n < 0:
		return 0
	}
	return n
}
