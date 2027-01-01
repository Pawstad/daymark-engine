package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/Pawstad/daymark-engine/internal/platform/cache"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

const (
	sessionCacheKeyPrefix = "session:"
	maxSessionCacheTTL    = 15 * time.Minute
)

// SessionCache is the narrow cache-aside contract satisfied by *cache.Client.
type SessionCache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key string, value any, ttl time.Duration) error
	Delete(ctx context.Context, keys ...string) error
}

var _ SessionCache = (*cache.Client)(nil)

// sessionCacheStore encapsulates Redis cache-aside serialization, TTL clamping, and eviction.
type sessionCacheStore struct {
	client SessionCache
	log    *slog.Logger
	maxTTL time.Duration
}

func newSessionCacheStore(client SessionCache, log *slog.Logger) *sessionCacheStore {
	return &sessionCacheStore{
		client: client,
		log:    log,
		maxTTL: maxSessionCacheTTL,
	}
}

// Get returns (session, true, nil) on a valid hit, (nil, false, 401) if the cached session
// is already expired, or (nil, false, nil) on cache miss / cache failure (fall back to Postgres).
func (c *sessionCacheStore) Get(ctx context.Context, accessHash string, now time.Time) (*VerifiedSession, bool, error) {
	if c.client == nil {
		return nil, false, nil
	}

	key := sessionCacheKey(accessHash)
	raw, err := c.client.Get(ctx, key)
	if err != nil {
		if !errors.Is(err, cache.ErrCacheMiss) {
			c.log.WarnContext(ctx, "auth.session_cache_read_failed", slog.String("error", err.Error()))
		}
		return nil, false, nil
	}

	var verified VerifiedSession
	if err := json.Unmarshal([]byte(raw), &verified); err != nil {
		_ = c.client.Delete(ctx, key)
		return nil, false, nil
	}
	if !verified.ExpiresAt.After(now) {
		_ = c.client.Delete(ctx, key)
		return nil, false, apperrors.Unauthorized(SessionRevokedMessage)
	}
	return &verified, true, nil
}

func (c *sessionCacheStore) Set(ctx context.Context, accessHash string, verified VerifiedSession, now time.Time) {
	if c.client == nil {
		return
	}
	ttl := verified.ExpiresAt.Sub(now)
	if ttl <= 0 {
		return
	}
	if ttl > c.maxTTL {
		ttl = c.maxTTL
	}

	payload, err := json.Marshal(verified)
	if err != nil {
		return
	}
	if err := c.client.Set(ctx, sessionCacheKey(accessHash), string(payload), ttl); err != nil {
		c.log.WarnContext(ctx, "auth.session_cache_write_failed", slog.String("error", err.Error()))
	}
}

func (c *sessionCacheStore) Evict(ctx context.Context, hashes ...string) {
	if c.client == nil || len(hashes) == 0 {
		return
	}
	keys := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if h != "" {
			keys = append(keys, sessionCacheKey(h))
		}
	}
	if len(keys) == 0 {
		return
	}
	if err := c.client.Delete(ctx, keys...); err != nil {
		c.log.WarnContext(ctx, "auth.session_cache_evict_failed", slog.String("error", err.Error()))
	}
}

func sessionCacheKey(accessHash string) string {
	return sessionCacheKeyPrefix + accessHash
}
