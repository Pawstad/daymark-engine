package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type RateLimitStore interface {
	IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error)
}

type RateLimitConfig struct {
	Scope  string
	Limit  int64
	Window time.Duration
}

func RateLimit(store RateLimitStore, log *slog.Logger, cfg RateLimitConfig) gin.HandlerFunc {
	scope := cfg.Scope
	if scope == "" {
		scope = "default"
	}

	return func(c *gin.Context) {
		if store == nil || cfg.Limit <= 0 || cfg.Window <= 0 {
			c.Next()
			return
		}

		route := c.FullPath()
		if route == "" {
			route = "_unmatched"
		}

		key := fmt.Sprintf("ratelimit:%s:%s:%s:%s", scope, c.Request.Method, route, c.ClientIP())
		count, err := store.IncrWithTTL(c.Request.Context(), key, cfg.Window)
		if err != nil {
			// Fail open on transient Redis outage while logging the degraded state.
			if log != nil {
				log.Warn("rate limit store unavailable; failing open", "scope", scope, "error", err)
			}
			c.Next()
			return
		}

		remaining := max(cfg.Limit-count, 0)
		c.Header("X-RateLimit-Limit", strconv.FormatInt(cfg.Limit, 10))
		c.Header("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))

		if count > cfg.Limit {
			retryAfter := max(int64(cfg.Window.Seconds()), 1)
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			response.Fail(c, log, apperrors.RateLimited("too many requests; please retry shortly"))
			return
		}

		c.Next()
	}
}
