package check

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itfightclub/rpmguard/internal/repo"
	"github.com/itfightclub/rpmguard/internal/testrepo"
)

// fakeChecker answers OK after delay and records how many calls overlap.
type fakeChecker struct {
	delay   time.Duration
	active  atomic.Int32
	maxSeen atomic.Int32
	calls   atomic.Int32
	onCheck func(repo.Package) // optional hook, called inside Check
}

func (f *fakeChecker) Check(ctx context.Context, p repo.Package) Result {
	f.calls.Add(1)
	n := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		m := f.maxSeen.Load()
		if n <= m || f.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	if f.onCheck != nil {
		f.onCheck(p)
	}
	select {
	case <-time.After(f.delay):
		return Result{Package: p, Status: OK, Size: p.Size}
	case <-ctx.Done():
		return Result{Package: p, Status: Error, Size: -1, Err: ctx.Err()}
	}
}

// packages produces n packages named p0..p(n-1), counting how many it has
// handed over.
func packages(n int, produced *atomic.Int32) func(func(repo.Package) error) error {
	return func(visit func(repo.Package) error) error {
		for i := range n {
			if produced != nil {
				produced.Add(1)
			}
			if err := visit(pkg(fmt.Sprintf("p%d.rpm", i), int64(i))); err != nil {
				return err
			}
		}
		return nil
	}
}

func TestRunAllResults(t *testing.T) {
	f := &fakeChecker{delay: time.Millisecond}
	seen := map[string]int{}
	// emit is not locked on purpose: Run promises to call it from one
	// goroutine, and -race checks that promise.
	err := Run(context.Background(), packages(200, nil), f, 3, func(r Result) { seen[r.Package.Path]++ })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(seen) != 200 {
		t.Errorf("got results for %d packages, want 200", len(seen))
	}
	for p, n := range seen {
		if n != 1 {
			t.Errorf("%s: %d results, want 1", p, n)
		}
	}
}

func TestRunConcurrency(t *testing.T) {
	for _, workers := range []int{1, 3, 8} {
		f := &fakeChecker{delay: 5 * time.Millisecond}
		if err := Run(context.Background(), packages(40, nil), f, workers, func(Result) {}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got := int(f.maxSeen.Load()); got != workers {
			t.Errorf("workers=%d: at most %d checks ran at once, want exactly %d", workers, got, workers)
		}
	}
}

// Streaming (ADR 0001): the parser waits while the workers are busy, so
// only a few packages are ever in flight, whatever the repository size.
func TestRunBackpressure(t *testing.T) {
	var produced, emitted atomic.Int32
	var worst int32
	f := &fakeChecker{delay: time.Millisecond}
	f.onCheck = func(repo.Package) {
		if d := produced.Load() - emitted.Load(); d > atomic.LoadInt32(&worst) {
			atomic.StoreInt32(&worst, d)
		}
	}
	const workers = 3
	err := Run(context.Background(), packages(500, &produced), f, workers, func(Result) { emitted.Add(1) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// In flight: one being produced, the job buffer, the workers, the
	// result buffer. Anything near 500 would mean the parser ran ahead.
	if limit := int32(1 + 4*workers); atomic.LoadInt32(&worst) > limit {
		t.Errorf("up to %d packages in flight, want at most %d", worst, limit)
	}
}

func TestRunProduceError(t *testing.T) {
	boom := errors.New("primary.xml: syntax error")
	var checked atomic.Int32
	f := &fakeChecker{delay: time.Millisecond}
	produce := func(visit func(repo.Package) error) error {
		for i := range 10 {
			if err := visit(pkg(fmt.Sprintf("p%d.rpm", i), 1)); err != nil {
				return err
			}
		}
		return boom
	}
	emitted := 0
	err := Run(context.Background(), produce, f, 3, func(Result) { emitted++; checked.Add(1) })
	if !errors.Is(err, boom) {
		t.Errorf("Run error = %v, want %v", err, boom)
	}
	if n := int(f.calls.Load()); n > 10 || emitted != n {
		t.Errorf("%d checks started, %d results emitted; want at most 10 started, and every started one emitted", n, emitted)
	}
}

// Run must not return while produce is still running: the caller closes
// the reader produce reads from as soon as Run returns (M4 review).
func TestRunWaitsForProducer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var finished atomic.Bool
	produce := func(visit func(repo.Package) error) error {
		// 3 packages for the workers, 3 queued: after the cancel each
		// worker picks up a queued one, sees the cancel and quits early.
		for i := range 6 {
			_ = visit(pkg(fmt.Sprintf("p%d.rpm", i), 0))
		}
		cancel()
		time.Sleep(200 * time.Millisecond) // e.g. still decoding the next package
		finished.Store(true)
		return ctx.Err()
	}
	_ = Run(ctx, produce, &fakeChecker{delay: time.Hour}, 3, func(Result) {})
	if !finished.Load() {
		t.Error("Run returned while produce was still running")
	}
}

// Cancelling stops the run promptly: no new checks, in-flight results still
// come through, and no goroutine is left behind.
func TestRunCanceled(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeChecker{delay: time.Hour} // only cancellation ends a check
	var once sync.Once
	f.onCheck = func(repo.Package) { once.Do(func() { go cancel() }) }
	done := make(chan error, 1)
	emitted := 0
	go func() { done <- Run(ctx, packages(1_000_000, nil), f, 3, func(Result) { emitted++ }) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if n := f.calls.Load(); n > 3 {
		t.Errorf("%d checks started, want at most the 3 workers' first ones", n)
	}
	if emitted != int(f.calls.Load()) {
		t.Errorf("emitted %d results for %d started checks; in-flight results must not be dropped", emitted, f.calls.Load())
	}
	// Goroutines exit asynchronously; give them a moment.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines after Run, %d before: something leaked", after, before)
	}
}

func TestRunBadWorkers(t *testing.T) {
	called := false
	produce := func(func(repo.Package) error) error { called = true; return nil }
	for _, w := range []int{0, -1} {
		if err := Run(context.Background(), produce, &fakeChecker{}, w, func(Result) {}); err == nil {
			t.Errorf("workers=%d: error = nil, want an error", w)
		}
	}
	if called {
		t.Error("produce was called despite an invalid worker count")
	}
}

// End to end with the real HTTPChecker: shared by the workers under -race.
func TestRunHTTP(t *testing.T) {
	tr := newRunRepo(t, 30)
	c := newHTTPChecker(t, tr.URL)
	counts := map[Status]int{}
	err := Run(context.Background(), func(visit func(repo.Package) error) error {
		for i := range 30 {
			size := int64(i)
			if i == 7 {
				size++ // one wrong size
			}
			if err := visit(pkg(fmt.Sprintf("p%d.rpm", i), size)); err != nil {
				return err
			}
		}
		return visit(pkg("missing.rpm", 1))
	}, c, 3, func(r Result) { counts[r.Status]++ })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if counts[OK] != 29 || counts[SizeMismatch] != 1 || counts[Missing] != 1 || len(counts) != 3 {
		t.Errorf("counts = %v, want 29 ok, 1 size_mismatch, 1 missing", counts)
	}
}

func newRunRepo(t *testing.T, n int) *testrepo.Repo {
	t.Helper()
	tr := testrepo.New(t)
	for i := range n {
		tr.AddFile(fmt.Sprintf("p%d.rpm", i), int64(i))
	}
	return tr
}
