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
	"testing"
	"time"

	"github.com/gin-gonic/gin"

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
