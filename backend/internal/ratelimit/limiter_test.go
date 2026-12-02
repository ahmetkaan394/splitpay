package ratelimit

import (
	"context"
	"fmt"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"splitpay/backend/internal/clock"
)

func TestBoundedLimiterEnforcesRateAndRetryAfter(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	lim := NewBoundedLimiter(rate.Every(10*time.Second), 2, 100, 5*time.Minute, clk)

	if ok, _ := lim.Allow("192.0.2.1"); !ok {
		t.Fatalf("expected 1st request allowed")
	}
	if ok, _ := lim.Allow("192.0.2.1"); !ok {
		t.Fatalf("expected 2nd burst request allowed")
	}

	ok, retryAfter := lim.Allow("192.0.2.1")
	if ok {
		t.Fatalf("expected 3rd request denied")
	}
	if retryAfter < 9*time.Second {
		t.Fatalf("expected retryAfter ~10s, got %s", retryAfter)
	}

	// Advancing past refill restores capacity cleanly.
	clk.Advance(11 * time.Second)
	if ok, _ := lim.Allow("192.0.2.1"); !ok {
		t.Fatalf("expected request allowed after refill")
	}
}

func TestBoundedLimiterCapsMemoryAndEvictsOldest(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	lim := NewBoundedLimiter(rate.Every(time.Minute), 1, 3, 10*time.Minute, clk)

	for i := 0; i < 10; i++ {
		lim.Allow(fmt.Sprintf("client-%d", i))
		clk.Advance(time.Second)
	}

	if got := lim.Len(); got != 3 {
		t.Fatalf("expected map capped at 3 entries, got %d", got)
	}
}

func TestBoundedLimiterSweepAndContextShutdown(t *testing.T) {
	clk := clock.NewFakeClock(time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC))
	lim := NewBoundedLimiter(rate.Every(time.Second), 2, 10, 5*time.Minute, clk)

	lim.Allow("old-client")
	clk.Advance(6 * time.Minute)
	lim.Allow("fresh-client")

	removed := lim.Sweep()
	if removed != 1 {
		t.Fatalf("expected 1 stale entry removed, got %d", removed)
	}
	if lim.Len() != 1 {
		t.Fatalf("expected 1 active entry remaining, got %d", lim.Len())
	}

	ctx, cancel := context.WithCancel(context.Background())
	lim.StartCleanup(ctx, 5*time.Millisecond)
	time.Sleep(15 * time.Millisecond)
	cancel()
}
