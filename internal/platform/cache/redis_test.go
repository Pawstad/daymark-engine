package cache

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestClient_EdgeGuardsWithoutNetwork(t *testing.T) {
	c := &Client{}

	if err := c.Delete(context.Background()); err != nil {
		t.Fatalf("expected Delete with zero keys to be a no-op, got: %v", err)
	}

	if _, err := c.IncrWithTTL(context.Background(), "ratelimit:test", 0); !errors.Is(err, ErrInvalidTTL) {
		t.Fatalf("expected ErrInvalidTTL for zero ttl, got: %v", err)
	}
	if _, err := c.IncrWithTTL(context.Background(), "ratelimit:test", -time.Second); !errors.Is(err, ErrInvalidTTL) {
		t.Fatalf("expected ErrInvalidTTL for negative ttl, got: %v", err)
	}
}
