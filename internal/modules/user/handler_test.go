package user

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/middleware"
	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type stubVerifier struct {
	sessions map[string]middleware.AuthenticatedUser
}

func (s stubVerifier) VerifySession(_ context.Context, rawToken string) (middleware.AuthenticatedUser, error) {
	u, ok := s.sessions[rawToken]
	if !ok {
		return middleware.AuthenticatedUser{}, apperrors.Unauthorized("invalid session")
	}
	return u, nil
}

type stubCSRF struct {
	valid map[uuid.UUID]string
}

func (s stubCSRF) VerifyCSRF(sessionID uuid.UUID, token string) bool {
	return token != "" && s.valid[sessionID] == token
}

func TestUserHandler_GetAndPatchMe_MobileAndWebFlows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	userID := uuid.New()
	mobileSessionID := uuid.New()
	webSessionID := uuid.New()

	repo := newFakeUserRepo()
	repo.profiles[userID] = &Profile{
		UserID:        userID,
		Email:         "alice@daymark.app",
		EmailVerified: false,
		DisplayName:   "Alice",
		Timezone:      "Asia/Jakarta",
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	verifier := stubVerifier{
		sessions: map[string]middleware.AuthenticatedUser{
			"mobile-tok": {UserID: userID, SessionID: mobileSessionID, ClientType: "mobile"},
			"web-cookie": {UserID: userID, SessionID: webSessionID, ClientType: "web"},
		},
	}
	csrf := stubCSRF{valid: map[uuid.UUID]string{webSessionID: "valid-csrf"}}

	h := NewHandler(NewService(repo, clock.NewFixed(now)), nil)
	r := gin.New()
	r.Use(middleware.RequestID(), middleware.Authenticate(verifier, csrf, nil))
	r.GET("/api/v1/me", h.GetMe)
	r.PATCH("/api/v1/me", h.PatchMe)

	// 1. GET /api/v1/me returns safe DTO with email_verified: false, Cache-Control: no-store, and no secret fields.
	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqGet.Header.Set("Authorization", "Bearer mobile-tok")
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, reqGet)

	if wGet.Code != http.StatusOK {
		t.Fatalf("GET /me: expected 200, got %d (%s)", wGet.Code, wGet.Body.String())
	}
	if wGet.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /me: expected Cache-Control=no-store, got %q", wGet.Header().Get("Cache-Control"))
	}
	body := wGet.Body.String()
	for _, forbidden := range []string{"password_hash", "confirm_verifier", "recover_verifier", "locked_until", "attempt_count"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GET /me leaked internal field %q: %s", forbidden, body)
		}
	}

	var env struct {
		Data ProfileResponse `json:"data"`
	}
	if err := json.Unmarshal(wGet.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal GET /me failed: %v", err)
	}
	if env.Data.ID != userID || env.Data.EmailVerified || env.Data.Timezone != "Asia/Jakarta" {
		t.Fatalf("unexpected GET /me data: %+v", env.Data)
	}

	// 2. PATCH /api/v1/me rejects spoofed user_id/email_verified and trailing JSON tokens.
	for _, badBody := range []string{
		`{"user_id":"` + uuid.New().String() + `","email_verified":true,"display_name":"Hacked","timezone":"UTC"}`,
		`{"display_name":"Alice","timezone":"UTC"}{"extra":true}`,
	} {
		reqBad := httptest.NewRequest(http.MethodPatch, "/api/v1/me", bytes.NewBufferString(badBody))
		reqBad.Header.Set("Authorization", "Bearer mobile-tok")
		reqBad.Header.Set("Content-Type", "application/json")
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("PATCH /me bad payload %s: expected 400, got %d (%s)", badBody, wBad.Code, wBad.Body.String())
		}
	}

	// 3. Legitimate Mobile PATCH updates only authenticated user's profile and preserves email_verified: false.
	reqPatch := httptest.NewRequest(http.MethodPatch, "/api/v1/me",
		bytes.NewBufferString(`{"display_name":"Alice Updated","timezone":"UTC"}`))
	reqPatch.Header.Set("Authorization", "Bearer mobile-tok")
	reqPatch.Header.Set("Content-Type", "application/json")
	wPatch := httptest.NewRecorder()
	r.ServeHTTP(wPatch, reqPatch)

	if wPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /me valid mobile: expected 200, got %d (%s)", wPatch.Code, wPatch.Body.String())
	}
	var patchEnv struct {
		Data ProfileResponse `json:"data"`
	}
	if err := json.Unmarshal(wPatch.Body.Bytes(), &patchEnv); err != nil {
		t.Fatalf("unmarshal PATCH /me failed: %v", err)
	}
	if patchEnv.Data.ID != userID || patchEnv.Data.DisplayName != "Alice Updated" || patchEnv.Data.EmailVerified {
		t.Fatalf("unexpected PATCH /me response: %+v", patchEnv.Data)
	}

	// 4. Web cookie PATCH enforces CSRF (403 without CSRF, 200 with valid CSRF).
	reqWebNoCSRF := httptest.NewRequest(http.MethodPatch, "/api/v1/me",
		bytes.NewBufferString(`{"display_name":"Web Alice","timezone":"Asia/Jakarta"}`))
	reqWebNoCSRF.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "web-cookie"})
	wWebNoCSRF := httptest.NewRecorder()
	r.ServeHTTP(wWebNoCSRF, reqWebNoCSRF)
	if wWebNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("web PATCH /me without CSRF: expected 403, got %d", wWebNoCSRF.Code)
	}

	reqWebOK := httptest.NewRequest(http.MethodPatch, "/api/v1/me",
		bytes.NewBufferString(`{"display_name":"Web Alice","timezone":"Asia/Jakarta"}`))
	reqWebOK.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "web-cookie"})
	reqWebOK.Header.Set(middleware.CSRFHeaderName, "valid-csrf")
	wWebOK := httptest.NewRecorder()
	r.ServeHTTP(wWebOK, reqWebOK)
	if wWebOK.Code != http.StatusOK {
		t.Fatalf("web PATCH /me with CSRF: expected 200, got %d (%s)", wWebOK.Code, wWebOK.Body.String())
	}
}

func TestUserHandler_UnauthenticatedReturns401(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewHandler(NewService(newFakeUserRepo(), clock.NewReal()), nil)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.GET("/api/v1/me", h.GetMe)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
	var env response.ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal 401 failed: %v", err)
	}
}
