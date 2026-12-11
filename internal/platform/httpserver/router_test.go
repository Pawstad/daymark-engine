package httpserver

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/config"
)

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
			Config: cfg,
			Logger: discardLog,
			DB:     stubPinger{},
			Redis:  stubPinger{},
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

		wDocs := httptest.NewRecorder()
		r.ServeHTTP(wDocs, httptest.NewRequest(http.MethodGet, "/api/docs", nil))
		if wDocs.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for /api/docs in production, got %d", wDocs.Code)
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
