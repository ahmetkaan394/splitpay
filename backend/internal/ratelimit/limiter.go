package ratelimit

import (
	"container/list"
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"splitpay/backend/internal/clock"
)

type bucketEntry struct {
	key      string
	limiter  *rate.Limiter
	lastSeen time.Time
}

// BoundedLimiter is a per-process, memory-bounded token-bucket rate limiter.
//
// When the entry map reaches maxEntries, the least-recently-seen key is evicted
// in O(1) time. A shutdown-aware cleanup goroutine also removes stale entries.
//
// Limitation: this limiter is in-memory per Go process and is not shared across
// multiple replicas or persisted across restarts.
type BoundedLimiter struct {
	mu         sync.Mutex
	rateLimit  rate.Limit
	burst      int
	maxEntries int
	entryTTL   time.Duration
	clk        clock.Clock

	entries map[string]*list.Element
	order   *list.List // front = most recently seen, back = least recently seen
}

// NewBoundedLimiter creates a BoundedLimiter with hard memory cap maxEntries.
func NewBoundedLimiter(r rate.Limit, burst int, maxEntries int, entryTTL time.Duration, clk clock.Clock) *BoundedLimiter {
	if maxEntries < 1 {
		maxEntries = 1
	}
	if burst < 1 {
		burst = 1
	}
	if entryTTL <= 0 {
		entryTTL = 15 * time.Minute
	}
	if clk == nil {
		clk = clock.RealClock{}
	}
	return &BoundedLimiter{
		rateLimit:  r,
		burst:      burst,
		maxEntries: maxEntries,
		entryTTL:   entryTTL,
		clk:        clk,
		entries:    make(map[string]*list.Element),
		order:      list.New(),
	}
}

// Allow reports whether key may proceed right now. When denied, retryAfter is
// the minimum wait duration before the next token becomes available.
func (l *BoundedLimiter) Allow(key string) (allowed bool, retryAfter time.Duration) {
	now := l.clk.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	var entry *bucketEntry
	if elem, ok := l.entries[key]; ok {
		l.order.MoveToFront(elem)
		entry = elem.Value.(*bucketEntry)
		entry.lastSeen = now
	} else {
		for len(l.entries) >= l.maxEntries {
			l.evictOldestLocked()
		}
		entry = &bucketEntry{
			key:      key,
			limiter:  rate.NewLimiter(l.rateLimit, l.burst),
			lastSeen: now,
		}
		// Seed limiter internal clock at now using AllowN(now, 0).
		entry.limiter.AllowN(now, 0)
		elem := l.order.PushFront(entry)
		l.entries[key] = elem
	}

	res := entry.limiter.ReserveN(now, 1)
	if !res.OK() {
		return false, time.Second
	}
	delay := res.DelayFrom(now)
	if delay == 0 {
		return true, 0
	}
	// Cancel reservation so rejected requests do not consume future capacity.
	res.CancelAt(now)
	if delay < time.Second {
		delay = time.Second
	}
	return false, delay
}

// Len returns the current number of tracked keys (primarily for tests/metrics).
func (l *BoundedLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// Sweep removes entries older than entryTTL relative to clk.Now().
func (l *BoundedLimiter) Sweep() int {
	cutoff := l.clk.Now().Add(-l.entryTTL)

	l.mu.Lock()
	defer l.mu.Unlock()

	removed := 0
	for {
		back := l.order.Back()
		if back == nil {
			break
		}
		entry := back.Value.(*bucketEntry)
		if entry.lastSeen.After(cutoff) {
			break
		}
		l.order.Remove(back)
		delete(l.entries, entry.key)
		removed++
	}
	return removed
}

// StartCleanup launches a background goroutine that sweeps stale entries every
// interval until ctx is canceled.
func (l *BoundedLimiter) StartCleanup(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				l.Sweep()
			}
		}
	}()
}

func (l *BoundedLimiter) evictOldestLocked() {
	back := l.order.Back()
	if back == nil {
		return
	}
	entry := back.Value.(*bucketEntry)
	l.order.Remove(back)
	delete(l.entries, entry.key)
}
