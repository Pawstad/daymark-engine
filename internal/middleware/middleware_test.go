package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

func TestRequestID_GeneratesAndPropagates(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("generates when missing", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestID())
		r.GET("/ping", func(c *gin.Context) {
			c.String(http.StatusOK, response.GetRequestID(c))
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))

		hdr := w.Header().Get(response.RequestIDHeader)
		if hdr == "" || hdr != w.Body.String() {
			t.Fatalf("expected non-empty matching request ID, header=%q body=%q", hdr, w.Body.String())
		}
	})

	t.Run("propagates valid incoming header", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestID())
		r.GET("/ping", func(c *gin.Context) {
			c.String(http.StatusOK, response.GetRequestID(c))
		})

		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set(response.RequestIDHeader, "client-req-42")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Header().Get(response.RequestIDHeader) != "client-req-42" || w.Body.String() != "client-req-42" {
			t.Fatalf("expected propagated request ID, header=%q body=%q", w.Header().Get(response.RequestIDHeader), w.Body.String())
		}
	})
}

func TestRequestLogger_LogsRequestMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))

	r := gin.New()
	r.Use(RequestID(), RequestLogger(log))
	r.GET("/api/v1/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	req.Header.Set(response.RequestIDHeader, "log-req-99")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	out := buf.String()
	for _, want := range []string{"http request", "log-req-99", "/api/v1/healthz", `"status":200`} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in log output, got: %s", want, out)
		}
	}
}

func TestCORS_AllowedAndDisallowedOrigins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CORS([]string{"http://localhost:5173"}))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	t.Run("allowed origin preflight returns 204 with credentials and Content-Type", func(t *testing.T) {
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
			t.Fatalf("expected uppercase GET in Allow-Methods, got %q", w.Header().Get("Access-Control-Allow-Methods"))
		}
		if !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Content-Type") {
			t.Fatalf("expected Content-Type in Allow-Headers, got %q", w.Header().Get("Access-Control-Allow-Headers"))
		}
	})

	t.Run("disallowed origin omits allow-origin header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("expected empty Allow-Origin for untrusted origin, got %q", w.Header().Get("Access-Control-Allow-Origin"))
		}
	})
}

func TestRateLimit_BlocksWhenExceededAndHandlesEdgeCases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("blocks after limit exceeded with 429 RATE_LIMITED", func(t *testing.T) {
		store := &stubRateStore{counts: map[string]int64{}}
		r := gin.New()
		r.Use(RequestID(), RateLimit(store, nil, 2, time.Minute))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		for i := 1; i <= 3; i++ {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			req.RemoteAddr = "127.0.0.1:1234"
			r.ServeHTTP(w, req)

			if i <= 2 && w.Code != http.StatusOK {
				t.Fatalf("request %d: expected 200, got %d", i, w.Code)
			}
			if i == 3 {
				if w.Code != http.StatusTooManyRequests {
					t.Fatalf("request 3: expected 429, got %d", w.Code)
				}
				var env response.ErrorEnvelope
				if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
					t.Fatalf("unmarshal 429 response failed: %v", err)
				}
				if env.Error.Code != apperrors.CodeRateLimited {
					t.Fatalf("expected code %q, got %q", apperrors.CodeRateLimited, env.Error.Code)
				}
			}
		}
	})

	t.Run("nil store passes through safely", func(t *testing.T) {
		r := gin.New()
		r.Use(RateLimit(nil, nil, 1, time.Minute))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 with nil store, got %d", w.Code)
		}
	})

	t.Run("store error fails open", func(t *testing.T) {
		store := &stubRateStore{err: errors.New("redis down")}
		r := gin.New()
		r.Use(RateLimit(store, nil, 1, time.Minute))
		r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 on store outage fail-open, got %d", w.Code)
		}
	})
}
