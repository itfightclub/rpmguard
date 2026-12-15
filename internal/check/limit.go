package check

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// burst is how many requests a host may get at once before the rate applies.
const burst = 3

// clock is time, replaceable in tests.
type clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Politeness settings (ADR 0003).
const (
	maxFailures  = 20               // consecutive failures before a host is stopped
	minRate      = 0.1              // a throttled host never drops below this (requests/second)
	recoverSteps = 50               // successes to climb back from half the rate
	defaultPause = 5 * time.Second  // 429 without a usable Retry-After
	maxPause     = 60 * time.Second // Retry-After is capped at this
	retryBackoff = time.Second      // wait before the first retry, times jitter
	maxBackoff   = 30 * time.Second // and at most this before a later one

	// countedAttempts is how many attempts per package count towards
	// maxFailures. With many retries, a few bad packages would otherwise
	// stop a healthy host.
	countedAttempts = 2

	minConfigRate = 0.01 // slowest rate that can be configured: one request per 100 s
)

// ErrHostStopped means rpmguard stopped sending requests to a host after
// maxFailures consecutive failures. The package could not be checked.
var ErrHostStopped = errors.New("host stopped responding")

// limiter is the request budget of one host name: a token bucket (up to burst
// tokens, refilled at rate per second; standard library only) and a pause
// set by Retry-After. All ports of the host share it, so a redirect from
// http to https doesn't double the load on the server.
type limiter struct {
	mu          sync.Mutex
	configured  float64 // the rate asked for; +Inf means no limit
	rate        float64 // current rate: lower after a 429, recovering
	tokens      float64
	last        time.Time // when tokens was last brought up to date
	pausedUntil time.Time
}

// bucket is one host:port: its host's limiter, plus the circuit breaker. The
// breaker is per port, because otherwise the answers of a healthy http port
// would keep resetting the failures of a dead https one.
type bucket struct {
	*limiter
	fails   int // consecutive; guarded by limiter.mu
	stopped bool
}

// wait takes one token, sleeping until one is available, the host's pause
// is over, or ctx ends. It fails with ErrHostStopped once the host is stopped.
func (b *bucket) wait(ctx context.Context, clk clock) error {
	for {
		b.mu.Lock()
		if b.stopped {
			b.mu.Unlock()
			return fmt.Errorf("%w after %d consecutive failures", ErrHostStopped, maxFailures)
		}
		now := clk.Now()
		var need time.Duration
		switch {
		case now.Before(b.pausedUntil):
			need = b.pausedUntil.Sub(now)
		case math.IsInf(b.rate, 1):
			b.mu.Unlock()
			return ctx.Err()
		default:
			if b.last.IsZero() {
				b.tokens, b.last = burst, now
			}
			b.tokens = math.Min(burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
			b.last = now
			// Compare with a little slack and round the wait up: with rates
			// like 2.7/s, float rounding can leave 0.9999999 tokens and a
			// wait that truncates to 0 ns, and the loop would spin forever.
			if b.tokens >= 1-1e-9 {
				b.tokens = math.Max(0, b.tokens-1)
				b.mu.Unlock()
				return nil
			}
			need = time.Duration(math.Ceil((1 - b.tokens) / b.rate * float64(time.Second)))
		}
		b.mu.Unlock()
		// Sleep outside the lock, then try again: another worker may have
		// taken the token in the meantime.
		if err := clk.Sleep(ctx, need); err != nil {
			return err
		}
	}
}

// throttle pauses the host until now+pause and halves its rate.
func (b *bucket) throttle(now time.Time, pause time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until := now.Add(pause); until.After(b.pausedUntil) {
		b.pausedUntil = until
	}
	// No saved-up burst after the pause: start from empty, refilling from
	// the moment the pause ends.
	b.tokens, b.last = 0, b.pausedUntil
	if !math.IsInf(b.rate, 1) {
		b.rate = math.Max(math.Min(minRate, b.configured), b.rate/2)
	}
}

// success records a definite answer: the failure count resets and a
// throttled rate climbs back by one step.
func (b *bucket) success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = 0
	if b.rate < b.configured {
		b.rate = math.Min(b.configured, b.rate+b.configured/recoverSteps)
	}
}

// failure records a timeout, connection error or 5xx; after maxFailures in
// a row the host is stopped.
func (b *bucket) failure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails++
	if b.fails >= maxFailures {
		b.stopped = true
	}
}

func (b *bucket) currentRate() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rate
}

// hosts holds one bucket per "host:port" and one limiter per host name.
type hosts struct {
	mu     sync.Mutex
	rate   float64
	m      map[string]*bucket
	limits map[string]*limiter
}

func hostName(u *url.URL) string {
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

// hostKey names the server behind u: lower case, no trailing dot, and the
// default port filled in, so http://Example.com and http://example.com:80
// share one bucket.
func hostKey(u *url.URL) string {
	host := hostName(u)
	port := u.Port()
	if port == "" {
		port = "80"
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		}
	}
	return net.JoinHostPort(host, port)
}

func (h *hosts) bucket(u *url.URL) *bucket {
	key, name := hostKey(u), hostName(u)
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.m[key]
	if !ok {
		l, ok := h.limits[name]
		if !ok {
			l = &limiter{configured: h.rate, rate: h.rate}
			h.limits[name] = l
		}
		b = &bucket{limiter: l}
		h.m[key] = b
	}
	return b
}

// checkRate validates a configured rate: 0 means DefaultRate, +Inf means
// unlimited, and anything else must be a positive number.
func checkRate(rate float64) (float64, error) {
	switch {
	case rate == 0:
		return DefaultRate, nil
	case math.IsNaN(rate) || rate < minConfigRate:
		// Below this, waits overflow time.Duration and the bucket spins.
		return 0, fmt.Errorf("http checker: rate %v must be at least %v requests/second (or +Inf for no limit)", rate, minConfigRate)
	}
	return rate, nil
}
