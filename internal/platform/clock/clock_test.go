package clock

import (
	"sync"
	"testing"
	"time"
)

func TestFixedClock(t *testing.T) {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	c := NewFixed(start)

	if !c.Now().Equal(start) {
		t.Fatalf("expected %v, got %v", start, c.Now())
	}

	c.Advance(25 * time.Minute)
	want := start.Add(25 * time.Minute)
	if !c.Now().Equal(want) {
		t.Fatalf("expected %v, got %v", want, c.Now())
	}
}

func TestFixedClock_ConcurrentSafe(t *testing.T) {
	c := NewFixed(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			c.Advance(time.Second)
		}()
		go func() {
			defer wg.Done()
			_ = c.Now()
		}()
	}
	wg.Wait()
}

func TestRealClock_ReturnsUTC(t *testing.T) {
	now := NewReal().Now()
	if now.Location() != time.UTC {
		t.Fatalf("expected UTC location, got %v", now.Location())
	}
}
