package check

import (
	"context"
	"fmt"
	"sync"

	"github.com/itfightclub/rpmguard/internal/repo"
)

// Run checks every package that produce hands to its visit callback, with
// workers concurrent calls to c.Check, and calls emit once per result.
//
// produce is typically repo.ReadPackages over the verified primary:
//
//	func(visit func(repo.Package) error) error { return repo.ReadPackages(r, visit) }
//
// Memory stays flat (ADR 0001): visit blocks while the workers are busy, so
// only a handful of packages are in flight. emit is called from the caller's
// goroutine only, never concurrently, so it needs no locking. Results come
// in completion order, not metadata order.
//
// If produce fails, in-flight checks are cancelled, their results are still
// emitted, and Run returns produce's error. If ctx is cancelled, Run stops
// starting checks, emits the results of those in flight, and returns
// ctx.Err(). Every goroutine Run starts has exited when it returns,
// including the one running produce.
//
// emit must not panic: the workers would be left blocked. A panic in a
// checker crashes the program, as a bug should.
func Run(ctx context.Context, produce func(visit func(repo.Package) error) error, c Checker, workers int, emit func(Result)) error {
	if workers < 1 {
		return fmt.Errorf("run: workers must be at least 1, got %d", workers)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan repo.Package, workers)
	results := make(chan Result, workers)

	// produceErr is read only after producerDone is closed, which happens
	// after it is written.
	var produceErr error
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		defer close(jobs)
		produceErr = produce(func(p repo.Package) error {
			select {
			case jobs <- p:
				return nil
			case <-runCtx.Done():
				return runCtx.Err()
			}
		})
		if produceErr != nil {
			cancel() // stop in-flight checks: the run has failed
		}
	}()

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for p := range jobs {
				if runCtx.Err() != nil {
					return // cancelled: start nothing new; the producer stops too
				}
				results <- c.Check(runCtx, p)
			}
		})
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	for r := range results {
		emit(r)
	}
	// Workers can quit before the producer does (after a cancel), so wait
	// for it explicitly: the caller may close the reader produce reads from
	// as soon as Run returns.
	<-producerDone
	if err := ctx.Err(); err != nil {
		return err
	}
	return produceErr
}
