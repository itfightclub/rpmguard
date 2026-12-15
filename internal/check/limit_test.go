package check

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/testrepo"
)

// fakeClock never really sleeps: Sleep moves the clock forward and adds up
// how long the caller would have waited.
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	slept time.Duration
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)} }

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	f.slept += d
	return nil
}

func (f *fakeClock) Slept() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slept
}

func limitedChecker(t *testing.T, tr *testrepo.Repo, rate float64) (*HTTPChecker, *fakeClock) {
	t.Helper()
	c := newHTTPChecker(t, tr.URL)
	c.Rate = rate
	clk := newFakeClock()
	c.clock = clk
	return c, clk
}

func near(got, want time.Duration) bool {
	return math.Abs(float64(got-want)) < float64(time.Millisecond)
}

// 10/s with a burst of 3: 13 requests to one host wait 10 × 100 ms.
func TestRateLimitOneHost(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	c, clk := limitedChecker(t, tr, 10)
	for range 13 {
		if r := check(t, c, pkg(bashPath, 100)); r.Status != OK {
			t.Fatalf("Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
		}
	}
	if got := clk.Slept(); !near(got, time.Second) {
		t.Errorf("waited %v in total, want 1s", got)
	}
}

// The zero value means the default, 10/s: gentle unless told otherwise.
func TestRateLimitDefault(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	c, clk := limitedChecker(t, tr, 0)
	for range 13 {
		check(t, c, pkg(bashPath, 100))
	}
	if got := clk.Slept(); !near(got, time.Second) {
		t.Errorf("waited %v in total, want 1s (default %v/s)", got, DefaultRate)
	}
}

// otherHost is r's URL under another host name: the rate limit goes by name,
// and every test server is on 127.0.0.1.
func otherHost(r *testrepo.Repo) string {
	return strings.Replace(r.URL.String(), "127.0.0.1", "localhost", 1)
}

func TestRateLimitPerHost(t *testing.T) {
	a, b := testrepo.New(t), testrepo.New(t)
	a.AddFile(bashPath, 100)
	b.AddFile(bashPath, 100)
	c, clk := limitedChecker(t, a, 10)
	other := pkg(bashPath, 100)
	other.Base = otherHost(b)
	for range 3 { // each host's burst, no waiting
		check(t, c, pkg(bashPath, 100))
		check(t, c, other)
	}
	if got := clk.Slept(); got != 0 {
		t.Errorf("waited %v, want 0: each host has its own bucket", got)
	}
}

// A redirect hop takes a token from the host it goes to.
func TestRateLimitRedirectHop(t *testing.T) {
	a, b := testrepo.New(t), testrepo.New(t)
	b.AddFile(bashPath, 100)
	a.Handle(bashPath, testrepo.Redirect(otherHost(b)+bashPath))
	c, clk := limitedChecker(t, a, 10)
	direct := pkg(bashPath, 100)
	direct.Base = otherHost(b)
	for range 3 { // use up b's burst directly
		check(t, c, direct)
	}
	if got := clk.Slept(); got != 0 {
		t.Fatalf("setup: waited %v, want 0", got)
	}
	if r := check(t, c, pkg(bashPath, 100)); r.Status != OK { // a (free) -> b (must wait)
		t.Fatalf("Status = %v, want %v (Err %v)", r.Status, OK, r.Err)
	}
	if got := clk.Slept(); !near(got, 100*time.Millisecond) {
		t.Errorf("waited %v, want 100ms for the hop to b", got)
	}
}

func TestRateLimitUnlimited(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	c, clk := limitedChecker(t, tr, math.Inf(1))
	for range 50 {
		check(t, c, pkg(bashPath, 100))
	}
	if got := clk.Slept(); got != 0 {
		t.Errorf("waited %v, want 0 with an unlimited rate", got)
	}
}

func TestRateLimitInvalid(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	for _, rate := range []float64{-1, math.NaN(), math.Inf(-1)} {
		c, _ := limitedChecker(t, tr, rate)
		if r := check(t, c, pkg(bashPath, 100)); r.Status != Error {
			t.Errorf("rate %v: Status = %v, want %v", rate, r.Status, Error)
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Errorf("server saw %d requests, want 0", n)
	}
}

// Waiting for a token gives up when the context ends.
func TestRateLimitCanceledWhileWaiting(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	c, _ := limitedChecker(t, tr, 10)
	for range 3 {
		check(t, c, pkg(bashPath, 100))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := c.Check(ctx, pkg(bashPath, 100))
	if r.Status != Error || !errors.Is(r.Err, context.Canceled) {
		t.Errorf("Status = %v, Err = %v; want %v wrapping context.Canceled", r.Status, r.Err, Error)
	}
	if n := len(tr.Requests()); n != 3 {
		t.Errorf("server saw %d requests, want 3", n)
	}
}

// The limiter is shared by all workers; under -race this checks it is safe.
func TestRateLimitConcurrent(t *testing.T) {
	tr := testrepo.New(t)
	for i := range 10 {
		tr.AddFile(fmt.Sprintf("p%d.rpm", i), 1)
	}
	c, clk := limitedChecker(t, tr, 10)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 10 {
				if r := c.Check(context.Background(), pkg(fmt.Sprintf("p%d.rpm", (i+g)%10), 1)); r.Status != OK {
					t.Errorf("Status = %v (Err %v)", r.Status, r.Err)
				}
			}
		})
	}
	wg.Wait()
	// 80 requests at 10/s after a burst of 3: at least 7.7 s of waiting in total.
	if got := clk.Slept(); got < 7700*time.Millisecond {
		t.Errorf("waited %v in total, want at least 7.7s", got)
	}
}

// Advance moves the clock without counting it as waiting (time passing
// between requests).
func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// Idle time doesn't save up: after a quiet minute a host still gets only the
// burst at once, not 600 requests.
func TestRateLimitBurstCap(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	c, clk := limitedChecker(t, tr, 10)
	check(t, c, pkg(bashPath, 100))
	clk.Advance(time.Minute)
	for range 13 {
		check(t, c, pkg(bashPath, 100))
	}
	if got := clk.Slept(); !near(got, time.Second) {
		t.Errorf("waited %v after idling, want 1s: idle time must not exceed the burst", got)
	}
}

// One bucket per server, however its URL is spelled (M4 review).
func TestHostKey(t *testing.T) {
	for in, want := range map[string]string{
		"http://example.com/x":       "example.com:80",
		"http://EXAMPLE.com:80/x":    "example.com:80",
		"http://example.com.:80/x":   "example.com:80",
		"https://example.com/x":      "example.com:443",
		"https://example.com:443/x":  "example.com:443",
		"https://example.com:8443/x": "example.com:8443",
		"http://[::1]/x":             "[::1]:80",
		"http://[::1]:8080/x":        "[::1]:8080",
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := hostKey(u); got != want {
			t.Errorf("hostKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// Rates so small that the wait overflows time.Duration are refused.
func TestRateTooSmall(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile(bashPath, 100)
	for rate, want := range map[float64]Status{1e-11: Error, 0.009: Error, 0.01: OK} {
		c, _ := limitedChecker(t, tr, rate)
		if r := check(t, c, pkg(bashPath, 100)); r.Status != want {
			t.Errorf("rate %v: Status = %v, want %v (Err %v)", rate, r.Status, want, r.Err)
		}
	}
}

// After a Retry-After pause, requests resume at the halved rate, not with a
// burst of tokens saved up during the pause (M4 review).
func TestNoBurstAfterPause(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile("ok.rpm", 1)
	tr.Handle("busy.rpm", testrepo.StatusHeader(http.StatusTooManyRequests, "Retry-After", "2"))
	c, clk := limitedChecker(t, tr, 10)
	check(t, c, pkg("busy.rpm", 1))
	for range 3 {
		check(t, c, pkg("ok.rpm", 1))
	}
	// 2s pause, then about 1/5 s per request at the halved rate (a little
	// less as it recovers); a burst would make it exactly 2s.
	if got := clk.Slept(); got < 2500*time.Millisecond {
		t.Errorf("waited %v for the pause and 3 requests, want over 2.5s: no burst after a pause", got)
	}
}

// http and https on one server are one server: redirecting every request
// from one to the other must not double the load it gets. But if only one of
// the ports is dead, the failures count for that one (M5 review).
func TestRateSharedAcrossPorts(t *testing.T) {
	h := &hosts{rate: 10, m: map[string]*bucket{}, limits: map[string]*limiter{}}
	at := func(s string) *bucket {
		u, err := url.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		return h.bucket(u)
	}
	clk := &fakeClock{now: time.Unix(0, 0)}
	for range 10 {
		for _, u := range []string{"http://example.com/", "https://EXAMPLE.com./"} {
			if err := at(u).wait(t.Context(), clk); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := clk.Slept(); !near(got, 1700*time.Millisecond) { // 20 requests, 3 at once
		t.Errorf("20 requests over two ports waited %v, want 1.7s", got)
	}
	for range maxFailures {
		at("http://example.com/").success()
		at("https://example.com/").failure()
	}
	if err := at("https://example.com/").wait(t.Context(), clk); !errors.Is(err, ErrHostStopped) {
		t.Errorf("dead port: error = %v, want ErrHostStopped", err)
	}
	if err := at("http://example.com/").wait(t.Context(), clk); err != nil {
		t.Errorf("healthy port: error = %v, want nil", err)
	}
}
