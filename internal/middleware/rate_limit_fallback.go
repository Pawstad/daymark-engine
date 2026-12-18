package middleware

import (
	"sync"
	"sync/atomic"
	"time"
)

const defaultMaxFallbackEntries = 10000

// RateLimitMetricsSnapshot is a point-in-time read of rate-limiter resilience telemetry.
type RateLimitMetricsSnapshot struct {
	FailOpenCount         int64
	FallbackAllowedCount  int64
	FallbackRejectedCount int64
	CircuitOpenCount      int64
	DegradedDuration      time.Duration
}

// RateLimitMetrics tracks fail-open, fallback, circuit-breaker, and degraded-mode duration.
type RateLimitMetrics struct {
	failOpenCount         atomic.Int64
	fallbackAllowedCount  atomic.Int64
	fallbackRejectedCount atomic.Int64
	circuitOpenCount      atomic.Int64
	degradedDurationNanos atomic.Int64
}

func NewRateLimitMetrics() *RateLimitMetrics {
	return &RateLimitMetrics{}
}

func (m *RateLimitMetrics) recordFailOpen() {
	if m != nil {
		m.failOpenCount.Add(1)
	}
}

func (m *RateLimitMetrics) recordFallbackAllowed() {
	if m != nil {
		m.fallbackAllowedCount.Add(1)
	}
}

func (m *RateLimitMetrics) recordFallbackRejected() {
	if m != nil {
		m.fallbackRejectedCount.Add(1)
	}
}

func (m *RateLimitMetrics) recordCircuitOpen() {
	if m != nil {
		m.circuitOpenCount.Add(1)
	}
}

func (m *RateLimitMetrics) addDegradedDuration(d time.Duration) {
	if m != nil && d > 0 {
		m.degradedDurationNanos.Add(int64(d))
	}
}

func (m *RateLimitMetrics) Snapshot() RateLimitMetricsSnapshot {
	if m == nil {
		return RateLimitMetricsSnapshot{}
	}
	return RateLimitMetricsSnapshot{
		FailOpenCount:         m.failOpenCount.Load(),
		FallbackAllowedCount:  m.fallbackAllowedCount.Load(),
		FallbackRejectedCount: m.fallbackRejectedCount.Load(),
		CircuitOpenCount:      m.circuitOpenCount.Load(),
		DegradedDuration:      time.Duration(m.degradedDurationNanos.Load()),
	}
}

type cbState int

const (
	cbClosed cbState = iota
	cbOpen
	cbHalfOpen
)

// rateLimitBreaker guards Redis calls so outages never stall login latency.
type rateLimitBreaker struct {
	mu            sync.Mutex
	state         cbState
	failures      int
	threshold     int
	cooldown      time.Duration
	openedAt      time.Time
	degradedSince time.Time
	probeInFlight bool
}

func newRateLimitBreaker(threshold int, cooldown time.Duration) *rateLimitBreaker {
	return &rateLimitBreaker{
		state:     cbClosed,
		threshold: threshold,
		cooldown:  cooldown,
	}
}

// AllowRedis returns (allowCall, isHalfOpenProbe).
func (b *rateLimitBreaker) AllowRedis(now time.Time) (bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case cbClosed:
		return true, false
	case cbOpen:
		if now.Sub(b.openedAt) >= b.cooldown {
			b.state = cbHalfOpen
			b.probeInFlight = true
			return true, true
		}
		return false, false
	case cbHalfOpen:
		if !b.probeInFlight {
			b.probeInFlight = true
			return true, true
		}
		return false, false
	default:
		return true, false
	}
}

// OnSuccess closes the breaker and returns (exitedDegraded, degradedDuration).
func (b *rateLimitBreaker) OnSuccess(now time.Time) (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.failures = 0
	b.probeInFlight = false
	if b.state != cbClosed {
		b.state = cbClosed
		dur := now.Sub(b.degradedSince)
		b.degradedSince = time.Time{}
		return true, dur
	}
	return false, 0
}

// OnFailure increments failure count and returns (justOpened, enteredDegraded).
func (b *rateLimitBreaker) OnFailure(now time.Time) (bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.probeInFlight = false
	if b.state == cbHalfOpen {
		b.state = cbOpen
		b.openedAt = now
		return true, false
	}

	b.failures++
	if b.state == cbClosed && b.failures >= b.threshold {
		b.state = cbOpen
		b.openedAt = now
		entered := b.degradedSince.IsZero()
		if entered {
			b.degradedSince = now
		}
		return true, entered
	}
	return false, false
}

// ReleaseProbe clears probeInFlight if a half-open probe was canceled or panicked before finishing.
func (b *rateLimitBreaker) ReleaseProbe() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == cbHalfOpen {
		b.probeInFlight = false
	}
}

type tokenBucketEntry struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

// localTokenBucket provides a bounded in-memory per-IP token bucket during Redis outages
// so single-IP password spraying is still throttled without failing closed on login.
type localTokenBucket struct {
	mu            sync.Mutex
	entries       map[string]*tokenBucketEntry
	capacity      float64
	refillRate    float64 // tokens per second
	window        time.Duration
	maxEntries    int
	evictInterval time.Duration
	lastEvict     time.Time
}

func newLocalTokenBucket(limit int64, window time.Duration, maxEntries int) *localTokenBucket {
	if maxEntries <= 0 {
		maxEntries = defaultMaxFallbackEntries
	}
	return &localTokenBucket{
		entries:       make(map[string]*tokenBucketEntry),
		capacity:      float64(limit),
		refillRate:    float64(limit) / window.Seconds(),
		window:        window,
		maxEntries:    maxEntries,
		evictInterval: min(window, time.Second),
	}
}

// Allow consumes 1 token for key at now. Returns (allowed, remaining).
func (tb *localTokenBucket) Allow(key string, now time.Time) (bool, int64) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	e, ok := tb.entries[key]
	if !ok {
		if len(tb.entries) >= tb.maxEntries && (tb.lastEvict.IsZero() || now.Sub(tb.lastEvict) >= tb.evictInterval) {
			tb.evictStaleLocked(now)
			tb.lastEvict = now
		}
		if len(tb.entries) >= tb.maxEntries {
			// Hard cap reached under distributed IP flood: fail open on fallback map growth.
			return true, 0
		}
		e = &tokenBucketEntry{
			tokens:     tb.capacity,
			lastRefill: now,
			lastSeen:   now,
		}
		tb.entries[key] = e
	}

	elapsed := now.Sub(e.lastRefill).Seconds()
	if elapsed > 0 {
		e.tokens = min(tb.capacity, e.tokens+elapsed*tb.refillRate)
		e.lastRefill = now
	}
	e.lastSeen = now

	if e.tokens < 1.0 {
		return false, 0
	}
	e.tokens -= 1.0
	return true, int64(e.tokens)
}

func (tb *localTokenBucket) evictStaleLocked(now time.Time) {
	for k, e := range tb.entries {
		if now.Sub(e.lastSeen) >= tb.window {
			delete(tb.entries, k)
		}
	}
}
