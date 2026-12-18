package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

const (
	defaultRedisRateLimitTimeout   = 75 * time.Millisecond
	defaultBreakerFailureThreshold = 3
	defaultBreakerOpenCooldown     = 15 * time.Second
)

type RateLimitPolicy int

const (
	RateLimitFailOpenWithFallback RateLimitPolicy = iota
	RateLimitFailClosed
)

type RateLimitStore interface {
	IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error)
}

type RateLimitConfig struct {
	Scope              string
	Limit              int64
	Window             time.Duration
	Policy             RateLimitPolicy
	RedisTimeout       time.Duration
	FailureThreshold   int
	OpenCooldown       time.Duration
	MaxFallbackEntries int
	Clock              clock.Clock
	Metrics            *RateLimitMetrics
}

func RateLimit(store RateLimitStore, log *slog.Logger, cfg RateLimitConfig) gin.HandlerFunc {
	scope := cfg.Scope
	if scope == "" {
		scope = "default"
	}
	redisTimeout := cfg.RedisTimeout
	if redisTimeout <= 0 {
		redisTimeout = defaultRedisRateLimitTimeout
	}
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = defaultBreakerFailureThreshold
	}
	cooldown := cfg.OpenCooldown
	if cooldown <= 0 {
		cooldown = defaultBreakerOpenCooldown
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}

	breaker := newRateLimitBreaker(threshold, cooldown)
	var fallback *localTokenBucket
	if cfg.Policy != RateLimitFailClosed && cfg.Limit > 0 && cfg.Window > 0 {
		fallback = newLocalTokenBucket(cfg.Limit, cfg.Window, cfg.MaxFallbackEntries)
	}

	return func(c *gin.Context) {
		if cfg.Limit <= 0 || cfg.Window <= 0 {
			c.Next()
			return
		}
		if store == nil && cfg.Policy != RateLimitFailClosed {
			c.Next()
			return
		}

		route := c.FullPath()
		if route == "" {
			route = "_unmatched"
		}
		key := fmt.Sprintf("ratelimit:%s:%s:%s:%s", scope, c.Request.Method, route, c.ClientIP())
		now := clk.Now().UTC()

		allowRedis := store != nil
		isProbe := false
		if allowRedis {
			allowRedis, isProbe = breaker.AllowRedis(now)
		}

		if allowRedis {
			resolved := false
			if isProbe {
				defer func() {
					if !resolved {
						breaker.ReleaseProbe()
					}
				}()
			}

			reqCtx, cancel := context.WithTimeout(c.Request.Context(), redisTimeout)
			count, err := store.IncrWithTTL(reqCtx, key, cfg.Window)
			cancel()

			if err == nil {
				resolved = true
				if exited, dur := breaker.OnSuccess(now); exited {
					cfg.Metrics.addDegradedDuration(dur)
					if log != nil {
						log.Info("ratelimit.degraded_mode_exit",
							"scope", scope,
							"degraded_duration_ms", dur.Milliseconds(),
						)
					}
				}
				writeRateLimitResult(c, log, cfg.Limit, count, cfg.Window)
				return
			}

			if c.Request.Context().Err() != nil {
				// Caller disconnected or canceled; do not count this as a Redis outage.
				c.Abort()
				return
			}

			resolved = true
			justOpened, enteredDegraded := breaker.OnFailure(now)
			if justOpened {
				cfg.Metrics.recordCircuitOpen()
			}
			if enteredDegraded && log != nil {
				log.Error("ratelimit.degraded_mode_enter",
					"scope", scope,
					"open_cooldown_s", int64(cooldown.Seconds()),
					"error", err.Error(),
				)
			}
			handleDegradedRateLimit(c, log, cfg, scope, key, now, cooldown, fallback, err)
			return
		}

		handleDegradedRateLimit(c, log, cfg, scope, key, now, cooldown, fallback, nil)
	}
}

func writeRateLimitResult(c *gin.Context, log *slog.Logger, limit, count int64, window time.Duration) {
	remaining := max(limit-count, 0)
	c.Header("X-RateLimit-Limit", strconv.FormatInt(limit, 10))
	c.Header("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))

	if count > limit {
		retryAfter := max(int64(window.Seconds()), 1)
		c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
		response.Fail(c, log, apperrors.RateLimited("too many requests; please retry shortly"))
		return
	}
	c.Next()
}

func handleDegradedRateLimit(
	c *gin.Context,
	log *slog.Logger,
	cfg RateLimitConfig,
	scope, key string,
	now time.Time,
	cooldown time.Duration,
	fallback *localTokenBucket,
	storeErr error,
) {
	if cfg.Policy == RateLimitFailClosed {
		retryAfter := max(int64(cooldown.Seconds()), 1)
		c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
		if log != nil {
			log.Warn("ratelimit.fail_closed", "scope", scope, "retry_after_s", retryAfter)
		}
		response.Fail(c, log, apperrors.ServiceUnavailable("rate limit service unavailable; please retry shortly"))
		return
	}

	cfg.Metrics.recordFailOpen()
	if log != nil {
		attrs := []any{"scope", scope, "mode", "local_fallback"}
		if storeErr != nil {
			attrs = append(attrs, "error", storeErr.Error())
		}
		log.Warn("ratelimit.fail_open", attrs...)
	}

	allowed, remaining := fallback.Allow(key, now)
	c.Header("X-RateLimit-Limit", strconv.FormatInt(cfg.Limit, 10))
	c.Header("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
	if !allowed {
		cfg.Metrics.recordFallbackRejected()
		retryAfter := max(int64(cfg.Window.Seconds()), 1)
		c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
		response.Fail(c, log, apperrors.RateLimited("too many requests; please retry shortly"))
		return
	}

	cfg.Metrics.recordFallbackAllowed()
	c.Next()
}
