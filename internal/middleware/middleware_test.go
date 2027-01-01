package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type stubRateStore struct {
	counts map[string]int64
	err    error
}

func (s *stubRateStore) IncrWithTTL(_ context.Context, key string, _ time.Duration) (int64, error) {
	if s.err != nil {
		return 0, s.err
	}
	s.counts[key]++
	return s.counts[key], nil
}

func TestRequestID_ValidatesLengthAndCharacters(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newEngine := func() *gin.Engine {
		r := gin.New()
		r.Use(RequestID())
		r.GET("/ping", func(c *gin.Context) {
			c.String(http.StatusOK, response.GetRequestID(c))
		})
		return r
	}

	t.Run("generates when missing", func(t *testing.T) {
		w := httptest.NewRecorder()
		newEngine().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))

		hdr := w.Header().Get(response.RequestIDHeader)
		if hdr == "" || hdr != w.Body.String() {
			t.Fatalf("expected non-empty matching request ID, header=%q body=%q", hdr, w.Body.String())
		}
	})

	t.Run("propagates valid incoming header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set(response.RequestIDHeader, "client.req_42-ok")
		w := httptest.NewRecorder()
		newEngine().ServeHTTP(w, req)

		if w.Header().Get(response.RequestIDHeader) != "client.req_42-ok" {
			t.Fatalf("expected propagated ID, got %q", w.Header().Get(response.RequestIDHeader))
		}
	})

	t.Run("replaces oversized (>64) or invalid-char headers", func(t *testing.T) {
		badIDs := []string{
			strings.Repeat("a", 65),
			"bad id with spaces",
			"bad\x1b[31mescape",
			"bad\"quote",
		}
		for _, bad := range badIDs {
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			req.Header.Set(response.RequestIDHeader, bad)
			w := httptest.NewRecorder()
			newEngine().ServeHTTP(w, req)

			got := w.Header().Get(response.RequestIDHeader)
			if got == bad || !isValidRequestID(got) {
				t.Fatalf("bad ID %q was not replaced safely; got %q", bad, got)
			}
		}
	})
}

func TestRequestLogger_LevelsAndNilSafety(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("logs metadata and severity by status", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&buf, nil))

		r := gin.New()
		r.Use(RequestID(), RequestLogger(log))
		r.GET("/ok", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.GET("/err", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })

		req := httptest.NewRequest(http.MethodGet, "/err", nil)
		req.Header.Set(response.RequestIDHeader, "log-req-99")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		out := buf.String()
		for _, want := range []string{"http request", "log-req-99", "/err", `"status":500`, `"level":"ERROR"`} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %q in log output, got: %s", want, out)
			}
		}
	})

	t.Run("nil logger does not panic", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestLogger(nil))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})
}

func TestCORS_VaryNormalizationAndPreflight(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CORS([]string{" http://localhost:5173 ", "*", ""}))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.OPTIONS("/ping", func(c *gin.Context) { c.String(http.StatusOK, "non-cors-options") })

	t.Run("allowed origin preflight returns 204 with credentials, Content-Type, and Expose-Headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/ping", nil)
		req.Header.Set("Origin", "http://localhost:5173")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", w.Code)
		}
		if w.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatal("expected Access-Control-Allow-Credentials=true")
		}
		if !strings.Contains(w.Header().Get("Access-Control-Allow-Methods"), "GET") {
			t.Fatalf("expected uppercase GET, got %q", w.Header().Get("Access-Control-Allow-Methods"))
		}
		if !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Content-Type") {
			t.Fatalf("expected Content-Type, got %q", w.Header().Get("Access-Control-Allow-Headers"))
		}
		if !strings.Contains(w.Header().Get("Access-Control-Expose-Headers"), "X-Request-ID") {
			t.Fatalf("expected X-Request-ID in Expose-Headers, got %q", w.Header().Get("Access-Control-Expose-Headers"))
		}
	})

	t.Run("disallowed and wildcard origins omit Allow-Origin but still send Vary: Origin", func(t *testing.T) {
		for _, origin := range []string{"https://evil.example.com", "*"} {
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			req.Header.Set("Origin", origin)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("origin %q must not be echoed", origin)
			}
			if !slices.Contains(w.Header().Values("Vary"), "Origin") {
				t.Fatalf("expected Vary: Origin even on disallowed origin %q", origin)
			}
		}
	})

	t.Run("non-CORS OPTIONS without Origin header passes through", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodOptions, "/ping", nil))
		if w.Code != http.StatusOK || w.Body.String() != "non-cors-options" {
			t.Fatalf("expected non-CORS OPTIONS to reach handler, got %d %q", w.Code, w.Body.String())
		}
	})
}

func TestRateLimit_ScopesMethodsUnmatchedAndHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("blocks after limit exceeded with 429, RATE_LIMITED, and Retry-After", func(t *testing.T) {
		store := &stubRateStore{counts: map[string]int64{}}
		r := gin.New()
		r.Use(RequestID(), RateLimit(store, nil, RateLimitConfig{Scope: "global", Limit: 2, Window: time.Minute}))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.POST("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		for i := 1; i <= 3; i++ {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			req.RemoteAddr = "127.0.0.1:1234"
			r.ServeHTTP(w, req)

			if i <= 2 && w.Code != http.StatusOK {
				t.Fatalf("GET #%d: expected 200, got %d", i, w.Code)
			}
			if i == 3 {
				if w.Code != http.StatusTooManyRequests {
					t.Fatalf("GET #3: expected 429, got %d", w.Code)
				}
				if w.Header().Get("Retry-After") != "60" {
					t.Fatalf("expected Retry-After=60, got %q", w.Header().Get("Retry-After"))
				}
				var env response.ErrorEnvelope
				if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
					t.Fatalf("unmarshal 429 failed: %v", err)
				}
				if env.Error.Code != apperrors.CodeRateLimited {
					t.Fatalf("expected %q, got %q", apperrors.CodeRateLimited, env.Error.Code)
				}
			}
		}

		// POST on same path must use its own bucket and NOT be blocked by GET quota.
		wPost := httptest.NewRecorder()
		reqPost := httptest.NewRequest(http.MethodPost, "/ping", nil)
		reqPost.RemoteAddr = "127.0.0.1:1234"
		r.ServeHTTP(wPost, reqPost)
		if wPost.Code != http.StatusOK {
			t.Fatalf("expected POST bucket independent of GET, got %d", wPost.Code)
		}

		// Unmatched 404 route must use _unmatched key segment.
		w404 := httptest.NewRecorder()
		req404 := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
		req404.RemoteAddr = "127.0.0.1:1234"
		r.ServeHTTP(w404, req404)
		if _, ok := store.counts["ratelimit:global:GET:_unmatched:127.0.0.1"]; !ok {
			t.Fatalf("expected _unmatched rate-limit key, got keys: %v", store.counts)
		}
	})

	t.Run("stacked limiters with different scopes do not collide", func(t *testing.T) {
		store := &stubRateStore{counts: map[string]int64{}}
		r := gin.New()
		r.Use(RateLimit(store, nil, RateLimitConfig{Scope: "global", Limit: 10, Window: time.Minute}))
		r.GET("/auth", RateLimit(store, nil, RateLimitConfig{Scope: "auth", Limit: 5, Window: time.Minute}), func(c *gin.Context) {
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/auth", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		r.ServeHTTP(httptest.NewRecorder(), req)

		if store.counts["ratelimit:global:GET:/auth:127.0.0.1"] != 1 || store.counts["ratelimit:auth:GET:/auth:127.0.0.1"] != 1 {
			t.Fatalf("expected separate scope counters = 1 each, got %v", store.counts)
		}
	})

	t.Run("nil store and store error fail open safely", func(t *testing.T) {
		for _, store := range []RateLimitStore{nil, &stubRateStore{err: errors.New("redis down")}} {
			r := gin.New()
			r.Use(RateLimit(store, nil, RateLimitConfig{Scope: "global", Limit: 1, Window: time.Minute}))
			r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200 fail-open, got %d", w.Code)
			}
		}
	})
}

func TestSecurityHeaders_DevAndProd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("dev sets baseline headers without HSTS", func(t *testing.T) {
		r := gin.New()
		r.Use(SecurityHeaders(false))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))

		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("missing baseline security headers: %v", w.Header())
		}
		if w.Header().Get("Strict-Transport-Security") != "" {
			t.Fatal("did not expect HSTS in non-production")
		}
	})

	t.Run("production adds HSTS", func(t *testing.T) {
		r := gin.New()
		r.Use(SecurityHeaders(true))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))

		if !strings.Contains(w.Header().Get("Strict-Transport-Security"), "max-age=31536000") {
			t.Fatalf("expected HSTS in production, got %q", w.Header().Get("Strict-Transport-Security"))
		}
	})
}

type slowFailRateStore struct {
	delay time.Duration
	err   error
	calls atomic.Int64
}

func (s *slowFailRateStore) IncrWithTTL(ctx context.Context, _ string, _ time.Duration) (int64, error) {
	s.calls.Add(1)
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return 0, s.err
}

func TestRateLimit_RedisDown_EngagesFallbackAndCircuitBreaker(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	store := &slowFailRateStore{delay: 400 * time.Millisecond, err: errors.New("redis hung")}
	metrics := NewRateLimitMetrics()

	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	r := gin.New()
	r.Use(RequestID(), RateLimit(store, log, RateLimitConfig{
		Scope:            "auth",
		Limit:            2,
		Window:           15 * time.Minute,
		Policy:           RateLimitFailOpenWithFallback,
		RedisTimeout:     50 * time.Millisecond,
		FailureThreshold: 2,
		OpenCooldown:     30 * time.Second,
		Clock:            clk,
		Metrics:          metrics,
	}))
	r.POST("/api/v1/auth/login", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Requests 1 & 2 hit Redis timeout (50ms), trip the circuit breaker, and are allowed by local fallback (limit=2).
	for i := 1; i <= 2; i++ {
		start := time.Now()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		req.RemoteAddr = "203.0.113.10:1234"
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("req #%d: expected 200 via fallback, got %d", i, w.Code)
		}
		if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
			t.Fatalf("req #%d exceeded Redis timeout budget (expected <250ms, delay=400ms): %v", i, elapsed)
		}
	}

	// Request 3: circuit is OPEN -> skips Redis entirely (calls stays 2) and fallback rejects with 429.
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req3.RemoteAddr = "203.0.113.10:1234"
	r.ServeHTTP(w3, req3)

	if store.calls.Load() != 2 {
		t.Fatalf("expected circuit breaker to skip Redis while open (calls=2), got %d", store.calls.Load())
	}
	if w3.Code != http.StatusTooManyRequests {
		t.Fatalf("req #3: expected 429 from local per-IP fallback, got %d", w3.Code)
	}
	if w3.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on fallback 429")
	}

	snap := metrics.Snapshot()
	if snap.FailOpenCount != 3 || snap.FallbackAllowedCount != 2 || snap.FallbackRejectedCount != 1 || snap.CircuitOpenCount != 1 {
		t.Fatalf("unexpected fallback metrics snapshot: %+v", snap)
	}
}

func TestRateLimit_RedisDown_RecordsFailOpenMetricsAndDegradedDuration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	store := &stubRateStore{counts: map[string]int64{}, err: errors.New("connection refused")}
	metrics := NewRateLimitMetrics()

	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	r := gin.New()
	r.Use(RequestID(), RateLimit(store, log, RateLimitConfig{
		Scope:            "auth",
		Limit:            5,
		Window:           time.Minute,
		Policy:           RateLimitFailOpenWithFallback,
		FailureThreshold: 1,
		OpenCooldown:     10 * time.Second,
		Clock:            clk,
		Metrics:          metrics,
	}))
	r.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Failure 1 opens circuit and enters degraded mode.
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, "/login", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 fail-open, got %d", w1.Code)
	}

	// Half-open probe after cooldown fails -> circuit re-opens and remains degraded.
	clk.Advance(10 * time.Second)
	wProbeFail := httptest.NewRecorder()
	r.ServeHTTP(wProbeFail, httptest.NewRequest(http.MethodPost, "/login", nil))
	if wProbeFail.Code != http.StatusOK {
		t.Fatalf("expected 200 during failed half-open probe fallback, got %d", wProbeFail.Code)
	}

	// Advance past second cooldown and restore Redis: half-open probe succeeds and exits degraded mode.
	clk.Advance(12 * time.Second)
	store.err = nil

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, "/login", nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 after recovery, got %d", w2.Code)
	}

	snap := metrics.Snapshot()
	if snap.DegradedDuration != 22*time.Second {
		t.Fatalf("DegradedDuration = %v, want 22s", snap.DegradedDuration)
	}
	if snap.CircuitOpenCount != 2 {
		t.Fatalf("CircuitOpenCount = %d, want 2 (initial open + failed half-open re-open)", snap.CircuitOpenCount)
	}
	logs := logBuf.String()
	for _, event := range []string{"ratelimit.fail_open", "ratelimit.degraded_mode_enter", "ratelimit.degraded_mode_exit"} {
		if !strings.Contains(logs, event) {
			t.Fatalf("expected structured log event %q in logs: %s", event, logs)
		}
	}
}

func TestRateLimit_FailClosedPolicy_Returns503WithRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name  string
		store RateLimitStore
	}{
		{"redis error", &stubRateStore{counts: map[string]int64{}, err: errors.New("redis down")}},
		{"nil store", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(RequestID(), RateLimit(tc.store, nil, RateLimitConfig{
				Scope:        "otp_send",
				Limit:        3,
				Window:       15 * time.Minute,
				Policy:       RateLimitFailClosed,
				OpenCooldown: 20 * time.Second,
			}))
			r.POST("/otp", func(c *gin.Context) { c.Status(http.StatusOK) })

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/otp", nil))

			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 for FailClosed policy, got %d", w.Code)
			}
			if w.Header().Get("Retry-After") != "20" {
				t.Fatalf("expected Retry-After=20, got %q", w.Header().Get("Retry-After"))
			}
			var env response.ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal 503 failed: %v", err)
			}
			if env.Error.Code != apperrors.CodeServiceUnavailable {
				t.Fatalf("expected %q, got %q", apperrors.CodeServiceUnavailable, env.Error.Code)
			}
		})
	}
}

func TestRateLimit_FallbackBoundsMemoryAndIsRaceFree(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clk := clock.NewFixed(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
	store := &slowFailRateStore{err: errors.New("redis down")}
	metrics := NewRateLimitMetrics()

	r := gin.New()
	r.Use(RequestID(), RateLimit(store, nil, RateLimitConfig{
		Scope:              "auth",
		Limit:              3,
		Window:             time.Minute,
		Policy:             RateLimitFailOpenWithFallback,
		FailureThreshold:   1,
		OpenCooldown:       time.Minute,
		MaxFallbackEntries: 4,
		Clock:              clk,
		Metrics:            metrics,
	}))
	r.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Concurrent requests from the same IP must remain race-free and respect fallback limit=3.
	var wg sync.WaitGroup
	var okCount, limitedCount atomic.Int64
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/login", nil)
			req.RemoteAddr = "198.51.100.5:4321"
			r.ServeHTTP(w, req)
			switch w.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusTooManyRequests:
				limitedCount.Add(1)
			}
		}()
	}
	wg.Wait()

	if okCount.Load() != 3 || limitedCount.Load() != 5 {
		t.Fatalf("expected 3 allowed and 5 rate-limited under fallback, got ok=%d limited=%d", okCount.Load(), limitedCount.Load())
	}

	// After window expires, stale entries are evicted and a new IP can acquire a slot.
	clk.Advance(2 * time.Minute)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "198.51.100.99:9999"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 after stale eviction, got %d", w.Code)
	}
}

func TestRateLimit_ClientCancel_DoesNotTripBreaker(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clk := clock.NewFixed(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC))
	metrics := NewRateLimitMetrics()

	// Healthy store that respects context cancellation just like go-redis.
	store := &ctxAwareRateStore{counts: map[string]int64{}}

	r := gin.New()
	r.Use(RequestID(), RateLimit(store, nil, RateLimitConfig{
		Scope:            "otp_send",
		Limit:            5,
		Window:           time.Minute,
		Policy:           RateLimitFailClosed,
		FailureThreshold: 2,
		OpenCooldown:     30 * time.Second,
		Clock:            clk,
		Metrics:          metrics,
	}))
	r.POST("/otp", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Send 3 client-canceled requests (exceeding FailureThreshold=2).
	for range 3 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest(http.MethodPost, "/otp", nil).WithContext(ctx)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
	}

	if snap := metrics.Snapshot(); snap.CircuitOpenCount != 0 {
		t.Fatalf("client cancellations must not open circuit breaker; CircuitOpenCount=%d", snap.CircuitOpenCount)
	}

	// Next healthy request must still succeed 200 (not 503 from a falsely opened breaker).
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, httptest.NewRequest(http.MethodPost, "/otp", nil))
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for healthy client after canceled requests, got %d", wOK.Code)
	}
}

type ctxAwareRateStore struct {
	mu     sync.Mutex
	counts map[string]int64
	err    error
}

func (s *ctxAwareRateStore) IncrWithTTL(ctx context.Context, key string, _ time.Duration) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	s.counts[key]++
	return s.counts[key], nil
}

type panicOnceRateStore struct {
	mu       sync.Mutex
	mode     string // "fail", "panic", "ok"
	counts   map[string]int64
}

func (s *panicOnceRateStore) IncrWithTTL(ctx context.Context, key string, _ time.Duration) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()

	switch mode {
	case "panic":
		panic("redis driver panic during probe")
	case "fail":
		return 0, errors.New("redis unavailable")
	default:
		s.mu.Lock()
		defer s.mu.Unlock()
		s.counts[key]++
		return s.counts[key], nil
	}
}

func TestRateLimit_HalfOpenProbePanicOrCancel_DoesNotWedgeBreaker(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("canceled half-open probe releases slot for next recovery probe", func(t *testing.T) {
		clk := clock.NewFixed(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC))
		store := &ctxAwareRateStore{counts: map[string]int64{}, err: errors.New("redis down")}
		metrics := NewRateLimitMetrics()

		r := gin.New()
		r.Use(RequestID(), RateLimit(store, nil, RateLimitConfig{
			Scope:            "auth",
			Limit:            10,
			Window:           time.Minute,
			Policy:           RateLimitFailOpenWithFallback,
			FailureThreshold: 1,
			OpenCooldown:     10 * time.Second,
			Clock:            clk,
			Metrics:          metrics,
		}))
		r.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })

		// Trip breaker.
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, "/login", nil))
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200 fail-open, got %d", w1.Code)
		}

		// Cooldown elapses; probe request is canceled by caller.
		clk.Advance(10 * time.Second)
		store.err = nil
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/login", nil).WithContext(ctx))

		// Next healthy request MUST probe Redis and exit degraded mode (not stay wedged).
		clk.Advance(2 * time.Second)
		wRecover := httptest.NewRecorder()
		r.ServeHTTP(wRecover, httptest.NewRequest(http.MethodPost, "/login", nil))
		if wRecover.Code != http.StatusOK {
			t.Fatalf("expected 200 after recovery, got %d", wRecover.Code)
		}
		if snap := metrics.Snapshot(); snap.DegradedDuration != 12*time.Second {
			t.Fatalf("expected breaker to recover and record DegradedDuration=12s, got %+v", snap)
		}
	})

	t.Run("panicking half-open probe releases slot for next recovery probe", func(t *testing.T) {
		clk := clock.NewFixed(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC))
		store := &panicOnceRateStore{mode: "fail", counts: map[string]int64{}}
		metrics := NewRateLimitMetrics()

		r := gin.New()
		r.Use(gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, _ any) {
			c.AbortWithStatus(http.StatusInternalServerError)
		}), RequestID(), RateLimit(store, nil, RateLimitConfig{
			Scope:            "auth",
			Limit:            10,
			Window:           time.Minute,
			Policy:           RateLimitFailOpenWithFallback,
			FailureThreshold: 1,
			OpenCooldown:     10 * time.Second,
			Clock:            clk,
			Metrics:          metrics,
		}))
		r.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })

		// Trip breaker.
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, "/login", nil))
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200 fail-open, got %d", w1.Code)
		}

		// Cooldown elapses; half-open probe panics inside store.
		clk.Advance(10 * time.Second)
		store.mode = "panic"
		wPanic := httptest.NewRecorder()
		r.ServeHTTP(wPanic, httptest.NewRequest(http.MethodPost, "/login", nil))
		if wPanic.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 from recovery middleware, got %d", wPanic.Code)
		}

		// Store is healthy again; next request MUST probe Redis and exit degraded mode.
		clk.Advance(5 * time.Second)
		store.mode = "ok"
		wRecover := httptest.NewRecorder()
		r.ServeHTTP(wRecover, httptest.NewRequest(http.MethodPost, "/login", nil))
		if wRecover.Code != http.StatusOK {
			t.Fatalf("expected 200 after probe panic recovery, got %d", wRecover.Code)
		}
		if snap := metrics.Snapshot(); snap.DegradedDuration != 15*time.Second {
			t.Fatalf("expected breaker to recover and record DegradedDuration=15s, got %+v", snap)
		}
	})
}

func TestLocalTokenBucket_FullMapSkipsRescanForExistingKeysAndThrottlesEviction(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	tb := newLocalTokenBucket(5, 15*time.Minute, 3)

	// Fill map to hard cap (3 active keys).
	for _, k := range []string{"ip-1", "ip-2", "ip-3"} {
		if allowed, _ := tb.Allow(k, t0); !allowed {
			t.Fatalf("expected initial request for %s allowed", k)
		}
	}
	if !tb.lastEvict.IsZero() {
		t.Fatalf("expected no eviction scan before map overflow, got lastEvict=%v", tb.lastEvict)
	}

	// Request for an existing key must NOT trigger an eviction scan even when len == maxEntries.
	if allowed, _ := tb.Allow("ip-1", t0.Add(100*time.Millisecond)); !allowed {
		t.Fatal("expected existing key allowed")
	}
	if !tb.lastEvict.IsZero() {
		t.Fatalf("existing key must not trigger full-map eviction scan, got lastEvict=%v", tb.lastEvict)
	}

	// First overflow key triggers one eviction scan and fails open (none expired yet).
	t1 := t0.Add(200 * time.Millisecond)
	if allowed, _ := tb.Allow("ip-4", t1); !allowed {
		t.Fatal("expected fail-open when map is full of fresh entries")
	}
	if !tb.lastEvict.Equal(t1) {
		t.Fatalf("expected lastEvict=%v after first overflow scan, got %v", t1, tb.lastEvict)
	}

	// Second overflow key within evictInterval (<1s) must skip rescanning (lastEvict unchanged).
	t2 := t0.Add(400 * time.Millisecond)
	if allowed, _ := tb.Allow("ip-5", t2); !allowed {
		t.Fatal("expected fail-open while eviction is throttled")
	}
	if !tb.lastEvict.Equal(t1) {
		t.Fatalf("expected eviction scan throttled (lastEvict still %v), got %v", t1, tb.lastEvict)
	}

	// After window expires, stale entries are evicted and the new key is tracked.
	t3 := t0.Add(16 * time.Minute)
	if allowed, _ := tb.Allow("ip-6", t3); !allowed {
		t.Fatal("expected new key allowed after stale eviction")
	}
	if !tb.lastEvict.Equal(t3) || len(tb.entries) != 1 {
		t.Fatalf("expected stale entries evicted leaving only ip-6 (len=1, lastEvict=%v), got len=%d lastEvict=%v", t3, len(tb.entries), tb.lastEvict)
	}
}

func TestRateLimit_FallbackRefillsSameIPOverTime(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	store := &stubRateStore{counts: map[string]int64{}, err: errors.New("redis down")}

	r := gin.New()
	// Limit=2 over 60s -> refill rate is 1 token every 30s.
	r.Use(RequestID(), RateLimit(store, nil, RateLimitConfig{
		Scope:            "auth",
		Limit:            2,
		Window:           time.Minute,
		Policy:           RateLimitFailOpenWithFallback,
		FailureThreshold: 1,
		OpenCooldown:     10 * time.Minute,
		Clock:            clk,
	}))
	r.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })

	send := func() int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "203.0.113.50:1234"
		r.ServeHTTP(w, req)
		return w.Code
	}

	// Exhaust 2 tokens.
	if code := send(); code != http.StatusOK {
		t.Fatalf("req #1: expected 200, got %d", code)
	}
	if code := send(); code != http.StatusOK {
		t.Fatalf("req #2: expected 200, got %d", code)
	}
	if code := send(); code != http.StatusTooManyRequests {
		t.Fatalf("req #3: expected 429, got %d", code)
	}

	// After 15s (0.5 tokens refilled), still blocked.
	clk.Advance(15 * time.Second)
	if code := send(); code != http.StatusTooManyRequests {
		t.Fatalf("after 15s (0.5 tokens): expected 429, got %d", code)
	}

	// After another 15s (1.0 token refilled), same IP is allowed again.
	clk.Advance(15 * time.Second)
	if code := send(); code != http.StatusOK {
		t.Fatalf("after 30s (1.0 token refilled): expected 200, got %d", code)
	}
}

type blockingProbeRateStore struct {
	mu      sync.Mutex
	fail    bool
	block   bool
	started chan struct{}
	release chan struct{}
	calls   atomic.Int64
}

func (s *blockingProbeRateStore) IncrWithTTL(_ context.Context, _ string, _ time.Duration) (int64, error) {
	s.calls.Add(1)
	s.mu.Lock()
	fail := s.fail
	block := s.block
	s.mu.Unlock()

	if fail {
		return 0, errors.New("redis down")
	}
	if block {
		close(s.started)
		<-s.release
	}
	return 1, nil
}

func TestRateLimit_HalfOpenAllowsOnlyOneConcurrentProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clk := clock.NewFixed(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC))
	store := &blockingProbeRateStore{
		fail:    true,
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	metrics := NewRateLimitMetrics()

	r := gin.New()
	r.Use(RequestID(), RateLimit(store, nil, RateLimitConfig{
		Scope:            "auth",
		Limit:            5,
		Window:           time.Minute,
		Policy:           RateLimitFailOpenWithFallback,
		RedisTimeout:     time.Second,
		FailureThreshold: 1,
		OpenCooldown:     10 * time.Second,
		Clock:            clk,
		Metrics:          metrics,
	}))
	r.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })

	// 1) Trip breaker (calls = 1).
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, "/login", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 fail-open, got %d", w1.Code)
	}

	// 2) Cooldown passes; configure store to block the single half-open probe.
	clk.Advance(10 * time.Second)
	store.mu.Lock()
	store.fail = false
	store.block = true
	store.mu.Unlock()

	probeDone := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/login", nil))
		probeDone <- w.Code
	}()
	<-store.started // Probe #1 is now in-flight inside Redis (calls = 2).

	// 3) Second concurrent request MUST skip Redis (use fallback) while Probe #1 is in flight.
	wConcurrent := httptest.NewRecorder()
	r.ServeHTTP(wConcurrent, httptest.NewRequest(http.MethodPost, "/login", nil))
	if wConcurrent.Code != http.StatusOK {
		t.Fatalf("expected 200 via fallback during in-flight probe, got %d", wConcurrent.Code)
	}
	if got := store.calls.Load(); got != 2 {
		t.Fatalf("expected only 1 concurrent half-open probe (total calls=2), got %d", got)
	}

	// 4) Unblock Probe #1 -> succeeds and exits degraded mode.
	close(store.release)
	if code := <-probeDone; code != http.StatusOK {
		t.Fatalf("expected half-open probe to succeed 200, got %d", code)
	}
	if snap := metrics.Snapshot(); snap.DegradedDuration != 10*time.Second {
		t.Fatalf("expected DegradedDuration=10s after probe recovery, got %+v", snap)
	}
}
