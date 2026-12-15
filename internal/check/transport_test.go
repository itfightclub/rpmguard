package check

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/testrepo"
)

func get(ctx context.Context, t *testing.T, c *HTTPChecker, tr *testrepo.Repo, path string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tr.URL.String()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: c.Limited(http.DefaultTransport)}).Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

// Downloads and checks share one failure count and one pause per host.
func TestLimitedShareTheHost(t *testing.T) {
	tr := testrepo.New(t)
	tr.AddFile("ok", 1)
	tr.Handle("broken", testrepo.Status(http.StatusInternalServerError))
	tr.Handle("busy", testrepo.StatusHeader(http.StatusServiceUnavailable, "Retry-After", "7"))
	c, clk := politeChecker(t, tr)
	for range maxFailures - 1 {
		_ = get(t.Context(), t, c, tr, "broken")
	}
	if err := get(t.Context(), t, c, tr, "ok"); err != nil { // resets the count
		t.Fatal(err)
	}
	for range maxFailures - 1 {
		_ = get(t.Context(), t, c, tr, "broken")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	tr.Handle("hangs", func(_ http.ResponseWriter, req *http.Request) { cancel(); <-req.Context().Done() })
	if err := get(cancelled, t, c, tr, "hangs"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if r := check(t, c, pkg("ok", 1)); r.Status != OK {
		t.Fatalf("after %d failures and a cancel: %v, %v; want %v", maxFailures-1, r.Status, r.Err, OK)
	}

	before := clk.Slept()
	_ = get(t.Context(), t, c, tr, "busy")
	if r := check(t, c, pkg("ok", 1)); r.Status != OK || clk.Slept()-before < 7*time.Second {
		t.Errorf("after Retry-After: %v, waited %v; want %v, at least 7s", r.Status, clk.Slept()-before, OK)
	}

	for range maxFailures {
		_ = get(t.Context(), t, c, tr, "broken")
	}
	n := requests(tr)
	err := get(t.Context(), t, c, tr, "ok")
	if !errors.Is(err, ErrHostStopped) || !strings.HasSuffix(Cause(err), "stopped responding") || requests(tr) != n {
		t.Errorf("after %d failures: %v (cause %q), %d more requests; want %v and none", maxFailures, err, Cause(err), requests(tr)-n, ErrHostStopped)
	}
}
