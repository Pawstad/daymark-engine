package clock

import "time"

// Clock abstracts time retrieval for deterministic testing across modules.
type Clock interface {
	Now() time.Time
}

type RealClock struct{}

func NewReal() RealClock {
	return RealClock{}
}

func (RealClock) Now() time.Time {
	return time.Now().UTC()
}

type FixedClock struct {
	current time.Time
}

func NewFixed(t time.Time) *FixedClock {
	return &FixedClock{current: t.UTC()}
}

func (f *FixedClock) Now() time.Time {
	return f.current
}

func (f *FixedClock) Advance(d time.Duration) {
	f.current = f.current.Add(d)
}
