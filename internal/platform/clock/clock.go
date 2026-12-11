package clock

import (
	"sync"
	"time"
)

// Clock abstracts time retrieval for deterministic testing across modules.
type Clock interface {
	Now() time.Time
}

type RealClock struct{}

func NewReal() RealClock {
	return RealClock{}
}

// Now returns the current wall-clock timestamp in UTC.
func (RealClock) Now() time.Time {
	return time.Now().UTC()
}

type FixedClock struct {
	mu      sync.RWMutex
	current time.Time
}

func NewFixed(t time.Time) *FixedClock {
	return &FixedClock{current: t.UTC()}
}

func (f *FixedClock) Now() time.Time {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.current
}

func (f *FixedClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = f.current.Add(d)
}
