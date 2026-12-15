package source

import (
	"context"
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// idleBody ends a download that sends nothing for a while. It only counts
// the time spent waiting in Read, so a slow consumer is not a problem.
type idleBody struct {
	rc      io.ReadCloser
	idle    time.Duration
	cancel  context.CancelFunc // ends the request, and so a blocked Read
	timer   *time.Timer
	stalled atomic.Bool
}

// newIdleBody wraps the body of a request whose context cancel ends. An idle
// of 0 means no limit.
func newIdleBody(rc io.ReadCloser, idle time.Duration, cancel context.CancelFunc) *idleBody {
	b := &idleBody{rc: rc, idle: idle, cancel: cancel}
	if idle > 0 {
		b.timer = time.AfterFunc(idle, func() {
			b.stalled.Store(true)
			cancel()
		})
		b.timer.Stop()
	}
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	if b.timer == nil {
		return b.rc.Read(p)
	}
	b.timer.Reset(b.idle)
	n, err := b.rc.Read(p)
	b.timer.Stop()
	if err != nil && err != io.EOF && b.stalled.Load() { //nolint:errorlint // readers return io.EOF itself
		err = stalledError{b.idle}
	}
	return n, err
}

func (b *idleBody) Close() error {
	if b.timer != nil {
		b.timer.Stop()
	}
	err := b.rc.Close()
	b.cancel()
	return err
}

// stalledError is a net.Error, so it counts as a timeout.
type stalledError struct{ idle time.Duration }

func (e stalledError) Error() string { return fmt.Sprintf("no data for %v", e.idle) }
func (stalledError) Timeout() bool   { return true }
func (stalledError) Temporary() bool { return true }
