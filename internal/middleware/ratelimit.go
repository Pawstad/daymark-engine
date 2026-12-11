package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type RateLimitStore interface {
	IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error)
}

func RateLimit(store RateLimitStore, log *slog.Logger, limit int64, window time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.Next()
			return
		}
		key := fmt.Sprintf("ratelimit:%s:%s", c.FullPath(), c.ClientIP())
		count, err := store.IncrWithTTL(c.Request.Context(), key, window)
		if err != nil {
			if log != nil {
				log.Warn("rate limit store unavailable; failing open", "error", err)
			}
			c.Next()
			return
		}
		if count > limit {
			response.Fail(c, log, apperrors.RateLimited("too many requests; please retry shortly"))
			return
		}
		c.Next()
	}
}
