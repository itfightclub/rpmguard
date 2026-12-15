package check

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/testrepo"
)

// politeChecker has a fake clock and no jitter, so waits are exact.
func politeChecker(t *testing.T, tr *testrepo.Repo) (*HTTPChecker, *fakeClock) {
	t.Helper()
	c, clk := limitedChecker(t, tr, 10)
	c.jitter = func() float64 { return 1 }
	return c, clk
}

func requests(tr *testrepo.Repo) int { return len(tr.Requests()) }

// afterPause is the wait for the first request after a pause: the bucket
// starts empty (no saved-up burst) and refills at the halved rate, 10/2 = 5/s.
const afterPause = 200 * time.Millisecond

func TestTooManyRequests(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile("next.rpm", 100)
	tr.Handle(bashPath, testrepo.StatusHeader(http.StatusTooManyRequests, "Retry-After", "7"))
	c, clk := politeChecker(t, tr)

	r := check(t, c, pkg(bashPath, 100))
	if r.Status != Error {
		t.Errorf("Status = %v, want %v: a 429 is never Missing", r.Status, Error)
	}
	if n := requests(tr); n != 1 {
		t.Errorf("server saw %d requests, want 1: a 429 is not retried", n)
	}
	if got := clk.Slept(); got != 0 {
		t.Fatalf("waited %v before the next request, want 0", got)
	}
	if got := c.hosts.bucket(tr.URL).currentRate(); got != 5 {
		t.Errorf("rate after 429 = %v, want 5 (halved)", got)
	}
	// The whole host pauses for Retry-After.
	if r := check(t, c, pkg("next.rpm", 100)); r.Status != OK {
		t.Fatalf("next: Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	if got := clk.Slept(); !near(got, 7*time.Second+afterPause) {
		t.Errorf("waited %v, want 7s (Retry-After) + %v", got, afterPause)
	}
}

func TestRetryAfterForms(t *testing.T) {
	now := newFakeClock().Now()
	for value, want := range map[string]time.Duration{
		"":                     5 * time.Second,  // none: default pause
		"0":                    0,                // "now"
		"3600":                 60 * time.Second, // capped
		"garbage":              5 * time.Second,
		"10000000000":          60 * time.Second, // overflows time.Duration if multiplied first (M4 review)
		"99999999999999999999": 5 * time.Second,  // not even an int: unreadable
		now.Add(20 * time.Second).Format(http.TimeFormat): 20 * time.Second, // HTTP date
		now.Add(-time.Hour).Format(http.TimeFormat):       0,                // in the past
	} {
		tr := testrepo.New(t)
		tr.AddFile("next.rpm", 100)
		h := testrepo.Status(http.StatusTooManyRequests)
		if value != "" {
			h = testrepo.StatusHeader(http.StatusTooManyRequests, "Retry-After", value)
		}
		tr.Handle(bashPath, h)
		c, clk := politeChecker(t, tr)
		check(t, c, pkg(bashPath, 100))
		check(t, c, pkg("next.rpm", 100))
		if got := clk.Slept(); !near(got, want+afterPause) {
			t.Errorf("Retry-After %q: waited %v, want %v + %v", value, got, want, afterPause)
		}
	}
}

// 503 with Retry-After: pause, then the one retry.
func TestServiceUnavailableRetried(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(bashPath, testrepo.Sequence(
		testrepo.StatusHeader(http.StatusServiceUnavailable, "Retry-After", "2"),
		testrepo.File(100),
	))
	c, clk := politeChecker(t, tr)
	r := check(t, c, pkg(bashPath, 100))
	if r.Status != OK {
		t.Errorf("Status = %v, want %v after the retry (Err %v)", r.Status, OK, r.Err)
	}
	if n := requests(tr); n != 2 {
		t.Errorf("server saw %d requests, want 2", n)
	}
	if got := clk.Slept(); !near(got, 2*time.Second+afterPause) {
		t.Errorf("waited %v, want 2s + %v", got, afterPause)
	}
}

func TestServerErrorRetriedOnce(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle("flaky.rpm", testrepo.Sequence(testrepo.Status(http.StatusInternalServerError), testrepo.File(100)))
	tr.Handle("broken.rpm", testrepo.Status(http.StatusBadGateway))
	c, clk := politeChecker(t, tr)

	if r := check(t, c, pkg("flaky.rpm", 100)); r.Status != OK {
		t.Errorf("flaky: Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	if got := clk.Slept(); !near(got, time.Second) {
		t.Errorf("flaky: waited %v, want 1s of backoff", got)
	}
	if r := check(t, c, pkg("broken.rpm", 100)); r.Status != Error {
		t.Errorf("broken: Status = %v, want %v", r.Status, Error)
	}
	if n := requests(tr); n != 4 {
		t.Errorf("server saw %d requests, want 4 (2 per package: one retry only)", n)
	}
}

func TestTimeoutRetried(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(bashPath, testrepo.Sequence(testrepo.Slow(5*time.Second, 100), testrepo.File(100)))
	c, _ := politeChecker(t, tr)
	c.Client.Timeout = 50 * time.Millisecond
	if r := check(t, c, pkg(bashPath, 100)); r.Status != OK {
		t.Errorf("Status = %v, want %v after the retry (Err %v)", r.Status, OK, r.Err)
	}
	if n := requests(tr); n != 2 {
		t.Errorf("server saw %d requests, want 2", n)
	}
}

// Definite answers are never retried.
func TestNoRetryForDefiniteAnswers(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusGone, http.StatusForbidden, http.StatusUnauthorized} {
		tr := testrepo.New(t)
		tr.Handle(bashPath, testrepo.Status(code))
		c, clk := politeChecker(t, tr)
		check(t, c, pkg(bashPath, 100))
		if n := requests(tr); n != 1 || clk.Slept() != 0 {
			t.Errorf("%d: %d requests and %v of waiting, want 1 and 0", code, n, clk.Slept())
		}
	}
}

func TestCanceledDuringBackoff(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle(bashPath, testrepo.Status(http.StatusInternalServerError))
	c, _ := politeChecker(t, tr)
	ctx, cancel := context.WithCancel(context.Background())
	c.clock = cancelOnSleep{c.clock, cancel}
	r := c.Check(ctx, pkg(bashPath, 100))
	if r.Status != Error || !errors.Is(r.Err, context.Canceled) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping context.Canceled", r.Status, r.Err, Error)
	}
	if n := requests(tr); n != 1 {
		t.Errorf("server saw %d requests, want 1: no retry after cancel", n)
	}
}

// cancelOnSleep cancels the context the first time anything sleeps, as if
// the user pressed Ctrl-C during a backoff.
type cancelOnSleep struct {
	clock
	cancel context.CancelFunc
}

func (c cancelOnSleep) Sleep(ctx context.Context, d time.Duration) error {
	c.cancel()
	return c.clock.Sleep(ctx, d)
}

// After 20 consecutive failures the host gets no more requests; its
// packages are Error, other hosts carry on.
func TestCircuitBreaker(t *testing.T) {
	bad, good := testrepo.New(t), testrepo.New(t)
	for i := range 15 {
		bad.Handle(fmt.Sprintf("p%d.rpm", i), testrepo.Status(http.StatusInternalServerError))
	}
	good.AddFile(bashPath, 100)
	c, _ := politeChecker(t, bad)

	for i := range 10 { // 2 attempts each: 20 failures
		if r := check(t, c, pkg(fmt.Sprintf("p%d.rpm", i), 100)); r.Status != Error {
			t.Fatalf("p%d: Status = %v, want %v", i, r.Status, Error)
		}
	}
	if n := requests(bad); n != 20 {
		t.Fatalf("setup: bad host saw %d requests, want 20", n)
	}
	r := check(t, c, pkg("p10.rpm", 100))
	if r.Status != Error || !errors.Is(r.Err, ErrHostStopped) {
		t.Errorf("after 20 failures: Status = %v, Err = %v; want %v wrapping ErrHostStopped", r.Status, r.Err, Error)
	}
	if n := requests(bad); n != 20 {
		t.Errorf("bad host saw %d requests, want still 20", n)
	}
	other := pkg(bashPath, 100)
	other.Base = good.URL.String()
	if r := check(t, c, other); r.Status != OK {
		t.Errorf("other host: Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	// A redirect to the stopped host isn't followed either.
	good.Handle("to-bad.rpm", testrepo.Redirect(bad.URL.String()+"p11.rpm"))
	redirected := pkg("to-bad.rpm", 100)
	redirected.Base = good.URL.String()
	if r := check(t, c, redirected); r.Status != Error || !errors.Is(r.Err, ErrHostStopped) {
		t.Errorf("redirect to stopped host: Status = %v, Err = %v; want ErrHostStopped", r.Status, r.Err)
	}
	if n := requests(bad); n != 20 {
		t.Errorf("bad host saw %d requests, want still 20", n)
	}
}

// Only consecutive failures count: one definite answer resets the count.
func TestCircuitBreakerResets(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle("fail.rpm", testrepo.Status(http.StatusInternalServerError))
	tr.AddFile("ok.rpm", 100)
	tr.Handle("gone.rpm", testrepo.Status(http.StatusNotFound))
	c, _ := politeChecker(t, tr)
	for round := range 3 {
		for range 9 { // 18 failures
			check(t, c, pkg("fail.rpm", 100))
		}
		reset := "ok.rpm"
		if round == 1 {
			reset = "gone.rpm" // a 404 is a definite answer too
		}
		check(t, c, pkg(reset, 100))
	}
	if r := check(t, c, pkg("ok.rpm", 100)); r.Status != OK {
		t.Errorf("Status = %v, want %v: the breaker must not trip on non-consecutive failures (Err %v)", r.Status, OK, r.Err)
	}
}

// After a 429 halves the rate, successes bring it back to the configured
// rate, gradually.
func TestRateRecovers(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile("ok.rpm", 100)
	tr.Handle("busy.rpm", testrepo.StatusHeader(http.StatusTooManyRequests, "Retry-After", "0"))
	c, _ := politeChecker(t, tr)
	check(t, c, pkg("busy.rpm", 100))
	check(t, c, pkg("busy.rpm", 100))
	b := c.hosts.bucket(tr.URL)
	if got := b.currentRate(); got != 2.5 {
		t.Fatalf("rate after two 429s = %v, want 2.5", got)
	}
	check(t, c, pkg("ok.rpm", 100))
	if got := b.currentRate(); got <= 2.5 || got >= 3 {
		t.Errorf("rate after one success = %v, want a small step up from 2.5", got)
	}
	for range 100 {
		check(t, c, pkg("ok.rpm", 100))
	}
	if got := b.currentRate(); got != 10 {
		t.Errorf("rate after 100 successes = %v, want 10 (and no higher)", got)
	}
}

func (b *bucket) failCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fails
}

// A redirector that sometimes answers 503 is healthy whenever it redirects:
// its failure count must reset, or it gets stopped although every package
// ends up OK (M4 review).
func TestRedirectorCountsSuccess(t *testing.T) {
	a, b := testrepo.New(t), testrepo.New(t)
	c, _ := politeChecker(t, a)
	for i := range 25 {
		p := fmt.Sprintf("p%d.rpm", i)
		b.AddFile(p, 1)
		a.Handle(p, testrepo.Sequence(testrepo.Status(http.StatusServiceUnavailable), testrepo.Redirect(b.URL.String()+p)))
		if r := check(t, c, pkg(p, 1)); r.Status != OK {
			t.Fatalf("%s: Status = %v, want %v (Err %v)", p, r.Status, OK, r.Err)
		}
	}
	if n := c.hosts.bucket(a.URL).failCount(); n > 1 {
		t.Errorf("redirector failure count = %d, want it reset by each redirect", n)
	}
}

// Waiting for the redirect target's token must not eat into the request
// timeout, and must not count as the target's failure (M4 review). Real
// clock: the bug is about real time passing.
func TestRedirectWaitOutsideTimeout(t *testing.T) {
	a, b := testrepo.New(t), testrepo.New(t)
	b.Handle("busy.rpm", testrepo.StatusHeader(http.StatusTooManyRequests, "Retry-After", "1"))
	b.AddFile(bashPath, 100)
	a.Handle(bashPath, testrepo.Redirect(b.URL.String()+bashPath))
	c := &HTTPChecker{BaseURL: a.URL, Client: &http.Client{Timeout: 300 * time.Millisecond}, UserAgent: testUA}

	busy := pkg("busy.rpm", 1)
	busy.Base = b.URL.String()
	check(t, c, busy) // b now pauses for 1s
	if r := check(t, c, pkg(bashPath, 100)); r.Status != OK {
		t.Errorf("Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	if na, nb := requests(a), requests(b); na != 1 || nb != 2 {
		t.Errorf("requests: a %d, b %d; want 1 and 2 (no timeout, no retry)", na, nb)
	}
	if n := c.hosts.bucket(b.URL).failCount(); n != 0 {
		t.Errorf("b's failure count = %d, want 0", n)
	}
}

// A redirect loop or a redirect to another scheme is a setup problem, not a
// host failure: Error, but not counted towards the circuit breaker.
func TestRedirectProblemsNotHostFailures(t *testing.T) {
	tr := testrepo.New(t)
	tr.Handle("loop.rpm", testrepo.Redirect("loop.rpm"))
	tr.Handle("ftp.rpm", testrepo.Redirect("ftp://ftp.example.com/x.rpm"))
	c, _ := politeChecker(t, tr)
	for _, p := range []string{"loop.rpm", "ftp.rpm"} {
		if r := check(t, c, pkg(p, 1)); r.Status != Error {
			t.Errorf("%s: Status = %v, want %v", p, r.Status, Error)
		}
	}
	if n := c.hosts.bucket(tr.URL).failCount(); n != 0 {
		t.Errorf("failure count = %d, want 0", n)
	}
	if n := requests(tr); n != 8 {
		t.Errorf("server saw %d requests, want 8 (7 for the loop, 1 for ftp, no retries)", n)
	}
}

// Every retry waits twice as long as the one before.
func TestRetriesSetting(t *testing.T) {
	for setting, want := range map[int]struct {
		requests int
		waited   time.Duration
	}{-1: {1, 0}, 0: {2, time.Second}, 3: {4, 7 * time.Second}} {
		tr := testrepo.New(t)
		tr.Handle(bashPath, testrepo.Status(http.StatusInternalServerError))
		c, clk := politeChecker(t, tr)
		c.Retries = setting
		if r := check(t, c, pkg(bashPath, 100)); r.Status != Error {
			t.Errorf("Retries %d: Status = %v, want %v", setting, r.Status, Error)
		}
		if n := requests(tr); n != want.requests || !near(clk.Slept(), want.waited) {
			t.Errorf("Retries %d: %d requests, waited %v; want %d, %v", setting, n, clk.Slept(), want.requests, want.waited)
		}
	}
}

// A few packages that always fail must not use up the breaker's 20 failures
// with their retries: the host is fine for all the others.
func TestRetriesDontStopAHealthyHost(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"500": testrepo.Status(http.StatusInternalServerError), "timeout": testrepo.Slow(5*time.Second, 1),
	} {
		tr := testrepo.New(t)
		c, _ := politeChecker(t, tr)
		c.Retries = 10
		if name == "timeout" {
			c.Client.Timeout = 50 * time.Millisecond
		}
		for _, p := range []string{"a.rpm", "b.rpm", "c.rpm"} {
			tr.Handle(p, h)
			check(t, c, pkg(p, 1))
		}
		c.Client.Timeout = 5 * time.Second
		if r := check(t, c, pkg("gone.rpm", 1)); r.Status != Missing {
			t.Errorf("%s: Status = %v, Err = %v; want %v", name, r.Status, r.Err, Missing)
		}
	}
}

// One bad package can't hold a worker or the whole host for long.
func TestRetryWaitsAreCapped(t *testing.T) {
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		most time.Duration
	}{
		"500":               {testrepo.Status(http.StatusInternalServerError), 4 * time.Minute},
		"503 + Retry-After": {testrepo.StatusHeader(http.StatusServiceUnavailable, "Retry-After", "60"), 2 * time.Minute},
	} {
		tr := testrepo.New(t)
		tr.Handle(bashPath, tc.h)
		c, clk := politeChecker(t, tr)
		c.Retries = 10
		check(t, c, pkg(bashPath, 1))
		if got := clk.Slept(); got > tc.most {
			t.Errorf("%s: waited %v, want at most %v", name, got, tc.most)
		}
	}
}
