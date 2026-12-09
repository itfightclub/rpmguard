package check

import (
	"context"
	"fmt"
	"math"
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

// bucket is a token bucket: up to burst tokens, refilled at rate per second.
// Standard library only (ADR 0003).
type bucket struct {
	mu     sync.Mutex
	rate   float64 // tokens per second; +Inf means no limit
	tokens float64
	last   time.Time // when tokens was last brought up to date
}

// wait takes one token, sleeping until one is available or ctx ends.
func (b *bucket) wait(ctx context.Context, clk clock) error {
	if math.IsInf(b.rate, 1) {
		return ctx.Err()
	}
	for {
		b.mu.Lock()
		now := clk.Now()
		if b.last.IsZero() {
			b.tokens, b.last = burst, now
		}
		b.tokens = math.Min(burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			b.mu.Unlock()
			return nil
		}
		need := time.Duration((1 - b.tokens) / b.rate * float64(time.Second))
		b.mu.Unlock()
		// Sleep outside the lock, then try again: another worker may have
		// taken the token in the meantime.
		if err := clk.Sleep(ctx, need); err != nil {
			return err
		}
	}
}

// hosts holds one bucket per host ("host:port", lower case).
type hosts struct {
	mu   sync.Mutex
	rate float64
	m    map[string]*bucket
}

func (h *hosts) bucket(host string) *bucket {
	host = strings.ToLower(host)
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.m[host]
	if !ok {
		b = &bucket{rate: h.rate}
		h.m[host] = b
	}
	return b
}

// checkRate validates a configured rate: 0 means DefaultRate, +Inf means
// unlimited, and anything else must be a positive number.
func checkRate(rate float64) (float64, error) {
	switch {
	case rate == 0:
		return DefaultRate, nil
	case math.IsNaN(rate) || rate < 0:
		return 0, fmt.Errorf("http checker: rate %v must be positive (or +Inf for no limit)", rate)
	}
	return rate, nil
}
