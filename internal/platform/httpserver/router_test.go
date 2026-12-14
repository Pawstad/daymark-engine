package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/platform/openapi"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

type stubRateLimitStore struct {
	count int64
}

func (s *stubRateLimitStore) IncrWithTTL(_ context.Context, _ string, _ time.Duration) (int64, error) {
	s.count++
	return s.count, nil
}

func TestNewRouter_SwaggerGateAndSecurityHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	discardLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	t.Run("development with SwaggerEnabled serves /api/docs and /api/openapi.yaml", func(t *testing.T) {
		cfg := &config.Config{
			App: config.AppConfig{
				Env:                "development",
				SwaggerEnabled:     true,
				CORSAllowedOrigins: []string{"http://localhost:5173"},
			},
		}
		r, err := NewRouter(RouterDeps{
			Config:         cfg,
			Logger:         discardLog,
			DB:             stubPinger{},
			Redis:          stubPinger{},
			RateLimitStore: &stubRateLimitStore{},
		})
		if err != nil {
			t.Fatalf("NewRouter failed: %v", err)
		}

		for _, path := range []string{"/api/v1/healthz", "/api/docs", "/api/openapi.yaml"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s: expected 200, got %d", path, w.Code)
			}
			if w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("GET %s: missing X-Content-Type-Options header", path)
			}
			if w.Header().Get("X-Request-ID") == "" {
				t.Fatalf("GET %s: missing X-Request-ID header", path)
			}
			if w.Header().Get("X-RateLimit-Limit") != "120" {
				t.Fatalf("GET %s: expected X-RateLimit-Limit=120, got %q", path, w.Header().Get("X-RateLimit-Limit"))
			}
			if w.Header().Get("X-RateLimit-Remaining") == "" {
				t.Fatalf("GET %s: missing X-RateLimit-Remaining header", path)
			}
		}

		wDocs := httptest.NewRecorder()
		r.ServeHTTP(wDocs, httptest.NewRequest(http.MethodGet, "/api/docs", nil))
		if wDocs.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /api/docs: expected Cache-Control=no-store, got %q", wDocs.Header().Get("Cache-Control"))
		}
		docsBody := wDocs.Body.String()
		for _, want := range []string{
			`url: "/api/openapi.yaml"`,
			`persistAuthorization: true`,
			`withCredentials: true`,
			`queryConfigEnabled: false`,
		} {
			if !strings.Contains(docsBody, want) {
				t.Fatalf("GET /api/docs: expected Swagger UI HTML to contain %q", want)
			}
		}

		wSpec := httptest.NewRecorder()
		r.ServeHTTP(wSpec, httptest.NewRequest(http.MethodGet, "/api/openapi.yaml", nil))
		if wSpec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /api/openapi.yaml: expected Cache-Control=no-store, got %q", wSpec.Header().Get("Cache-Control"))
		}
		specBody := wSpec.Body.String()
		for _, want := range []string{
			"SERVICE_UNAVAILABLE",
			"CSRFToken:",
			"name: X-CSRF-Token",
			"X-Request-ID:",
			"X-RateLimit-Limit:",
			"X-RateLimit-Remaining:",
			"Retry-After:",
		} {
			if !strings.Contains(specBody, want) {
				t.Fatalf("GET /api/openapi.yaml: expected spec to contain %q", want)
			}
		}
		for _, forbidden := range []string{"/api/v1/auth/", "/api/v1/me"} {
			if strings.Contains(specBody, forbidden) {
				t.Fatalf("GET /api/openapi.yaml: must not advertise unimplemented endpoint %q", forbidden)
			}
		}
	})

	t.Run("development with SwaggerEnabled=false disables /api/docs and /api/openapi.yaml", func(t *testing.T) {
		cfg := &config.Config{
			App: config.AppConfig{
				Env:            "development",
				SwaggerEnabled: false,
			},
		}
		r, err := NewRouter(RouterDeps{
			Config: cfg,
			Logger: discardLog,
			DB:     stubPinger{},
			Redis:  stubPinger{},
		})
		if err != nil {
			t.Fatalf("NewRouter failed: %v", err)
		}

		for _, path := range []string{"/api/docs", "/api/openapi.yaml"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != http.StatusNotFound {
				t.Fatalf("GET %s with SwaggerEnabled=false: expected 404, got %d", path, w.Code)
			}
		}
	})

	t.Run("production disables Swagger and enables HSTS", func(t *testing.T) {
		cfg := &config.Config{
			App: config.AppConfig{
				Env:            "production",
				SwaggerEnabled: true, // must still be blocked in production
			},
		}
		r, err := NewRouter(RouterDeps{
			Config: cfg,
			Logger: discardLog,
			DB:     stubPinger{},
			Redis:  stubPinger{},
		})
		if err != nil {
			t.Fatalf("NewRouter failed: %v", err)
		}

		for _, path := range []string{"/api/docs", "/api/openapi.yaml"} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for %s in production, got %d", path, w.Code)
			}
		}

		wHealth := httptest.NewRecorder()
		r.ServeHTTP(wHealth, httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil))
		if wHealth.Code != http.StatusOK {
			t.Fatalf("expected 200 for /api/v1/healthz, got %d", wHealth.Code)
		}
		if wHealth.Header().Get("Strict-Transport-Security") == "" {
			t.Fatal("expected HSTS header in production")
		}
	})
}

func TestOpenAPI_ErrorCodesMatchSharedErrors(t *testing.T) {
	allCodes := []apperrors.Code{
		apperrors.CodeValidation,
		apperrors.CodeUnauthorized,
		apperrors.CodeForbidden,
		apperrors.CodeNotFound,
		apperrors.CodeConflict,
		apperrors.CodeBusinessRule,
		apperrors.CodeRateLimited,
		apperrors.CodeServiceUnavailable,
		apperrors.CodeInternal,
	}

	for _, code := range allCodes {
		if !openapi.ErrorCode(code).Valid() {
			t.Fatalf("shared error code %q missing from OpenAPI ErrorCode enum", code)
		}
	}
}
