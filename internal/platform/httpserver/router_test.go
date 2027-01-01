package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/modules/auth"
	"github.com/Pawstad/daymark-engine/internal/modules/user"
	"github.com/Pawstad/daymark-engine/internal/platform/cache"
	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	"github.com/Pawstad/daymark-engine/internal/platform/openapi"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

type stubRateLimitStore struct {
	counts map[string]int64
}

func (s *stubRateLimitStore) IncrWithTTL(_ context.Context, key string, _ time.Duration) (int64, error) {
	if s.counts == nil {
		s.counts = make(map[string]int64)
	}
	s.counts[key]++
	return s.counts[key], nil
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
		for _, expectedPath := range []string{
			"/api/v1/auth/register:",
			"/api/v1/auth/login:",
			"/api/v1/auth/refresh:",
			"/api/v1/auth/logout:",
			"/api/v1/auth/logout-all:",
			"/api/v1/auth/sessions:",
			"/api/v1/auth/sessions/{sessionId}:",
			"/api/v1/me:",
		} {
			if !strings.Contains(specBody, expectedPath) {
				t.Fatalf("GET /api/openapi.yaml: expected Phase 2 endpoint %q", expectedPath)
			}
		}
		for _, forbidden := range []string{"/api/v1/auth/confirm", "/api/v1/auth/recover"} {
			if strings.Contains(specBody, forbidden) {
				t.Fatalf("GET /api/openapi.yaml: must not advertise deferred endpoint %q", forbidden)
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

func TestNewRouter_AuthRateLimitAndProtectedRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	discardLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	cfg := &config.Config{App: config.AppConfig{Env: "test"}}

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

	// Protected /api/v1/me rejects unauthenticated caller with 401.
	wMe := httptest.NewRecorder()
	r.ServeHTTP(wMe, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if wMe.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/me without credentials: expected 401, got %d", wMe.Code)
	}

	// /api/v1/auth/login uses the stricter 10/15m auth limiter (11th request hits 429)
	// while /api/v1/healthz remains on the 120/m global bucket.
	for i := 1; i <= 11; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		req.RemoteAddr = "198.51.100.10:1234"
		r.ServeHTTP(w, req)
		if i <= 10 && w.Code == http.StatusTooManyRequests {
			t.Fatalf("POST /api/v1/auth/login #%d: unexpected 429 before limit=10", i)
		}
		if i == 11 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("POST /api/v1/auth/login #11: expected 429 from auth limiter, got %d", w.Code)
		}
	}

	wHealth := httptest.NewRecorder()
	reqHealth := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	reqHealth.RemoteAddr = "198.51.100.10:1234"
	r.ServeHTTP(wHealth, reqHealth)
	if wHealth.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/healthz should not be blocked by auth limiter, got %d", wHealth.Code)
	}
}

type stubRouterSessionCache struct {
	entries map[string]string
}

func (c *stubRouterSessionCache) Get(_ context.Context, key string) (string, error) {
	v, ok := c.entries[key]
	if !ok {
		return "", cache.ErrCacheMiss
	}
	return v, nil
}
func (c *stubRouterSessionCache) Set(_ context.Context, key string, val any, _ time.Duration) error {
	if s, ok := val.(string); ok {
		c.entries[key] = s
	}
	return nil
}
func (c *stubRouterSessionCache) Delete(_ context.Context, keys ...string) error {
	for _, k := range keys {
		delete(c.entries, k)
	}
	return nil
}

type stubRouterUserRepo struct {
	profile *user.Profile
}

func (r *stubRouterUserRepo) GetProfileByUserID(_ context.Context, id uuid.UUID) (*user.Profile, error) {
	if r.profile == nil || r.profile.UserID != id {
		return nil, user.ErrProfileNotFound
	}
	cp := *r.profile
	return &cp, nil
}

func (r *stubRouterUserRepo) UpdateProfile(_ context.Context, id uuid.UUID, name, tz string, at time.Time) (*user.Profile, error) {
	if r.profile == nil || r.profile.UserID != id {
		return nil, user.ErrProfileNotFound
	}
	r.profile.DisplayName = name
	r.profile.Timezone = tz
	r.profile.UpdatedAt = at.UTC()
	cp := *r.profile
	return &cp, nil
}

func TestNewRouter_CompositeHandlerAndSessionVerifierAdapter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	discardLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)

	userID := uuid.New()
	sessionID := uuid.New()
	familyID := uuid.New()

	// Seed valid and expired sessions directly in cache so SessionVerifierAdapter runs through real auth.Service.
	validPayload, _ := json.Marshal(auth.VerifiedSession{
		SessionID:  sessionID,
		UserID:     userID,
		FamilyID:   familyID,
		ClientType: auth.ClientTypeMobile,
		ExpiresAt:  now.Add(15 * time.Minute),
	})
	expiredPayload, _ := json.Marshal(auth.VerifiedSession{
		SessionID:  uuid.New(),
		UserID:     userID,
		FamilyID:   familyID,
		ClientType: auth.ClientTypeMobile,
		ExpiresAt:  now.Add(-time.Minute),
	})
	sc := &stubRouterSessionCache{entries: map[string]string{
		"session:" + auth.HashToken("valid-mobile-tok"):   string(validPayload),
		"session:" + auth.HashToken("expired-mobile-tok"): string(expiredPayload),
	}}

	authSvc := auth.NewService(auth.ServiceDeps{Cache: sc, Clock: clk, Logger: discardLog})
	userRepo := &stubRouterUserRepo{profile: &user.Profile{
		UserID:      userID,
		Email:       "wired@daymark.app",
		DisplayName: "Wired User",
		Timezone:    "UTC",
		CreatedAt:   now,
		UpdatedAt:   now,
	}}
	userHandler := user.NewHandler(user.NewService(userRepo, clk), discardLog)

	r, err := NewRouter(RouterDeps{
		Config:          &config.Config{App: config.AppConfig{Env: "test"}},
		Logger:          discardLog,
		DB:              stubPinger{},
		Redis:           stubPinger{},
		Clock:           clk,
		UserHandler:     userHandler, // AuthHandler intentionally nil to also exercise 503 guard.
		SessionVerifier: SessionVerifierAdapter{Service: authSvc},
		CSRFVerifier:    authSvc,
	})
	if err != nil {
		t.Fatalf("NewRouter failed: %v", err)
	}

	// 1. Unconfigured AuthHandler returns 503 SERVICE_UNAVAILABLE via requireHandler.
	w503 := httptest.NewRecorder()
	r.ServeHTTP(w503, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(`{}`)))
	if w503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil AuthHandler: expected 503, got %d", w503.Code)
	}

	// 2. Expired session verified via SessionVerifierAdapter returns 401.
	reqExp := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqExp.Header.Set("Authorization", "Bearer expired-mobile-tok")
	wExp := httptest.NewRecorder()
	r.ServeHTTP(wExp, reqExp)
	if wExp.Code != http.StatusUnauthorized {
		t.Fatalf("expired token via SessionVerifierAdapter: expected 401, got %d", wExp.Code)
	}

	// 3. Valid mobile token passes SessionVerifierAdapter + Authenticate transport check -> CompositeHandler.GetMe -> 200.
	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqGet.Header.Set("Authorization", "Bearer valid-mobile-tok")
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK || !strings.Contains(wGet.Body.String(), "wired@daymark.app") {
		t.Fatalf("GET /api/v1/me wired: expected 200 with email, got %d (%s)", wGet.Code, wGet.Body.String())
	}

	// 4. PATCH /api/v1/me delegates through CompositeHandler.PatchMe -> 200.
	reqPatch := httptest.NewRequest(http.MethodPatch, "/api/v1/me",
		bytes.NewBufferString(`{"display_name":"Updated","timezone":"Asia/Jakarta"}`))
	reqPatch.Header.Set("Authorization", "Bearer valid-mobile-tok")
	wPatch := httptest.NewRecorder()
	r.ServeHTTP(wPatch, reqPatch)
	if wPatch.Code != http.StatusOK || !strings.Contains(wPatch.Body.String(), "Asia/Jakarta") {
		t.Fatalf("PATCH /api/v1/me wired: expected 200 with Asia/Jakarta, got %d (%s)", wPatch.Code, wPatch.Body.String())
	}
}
