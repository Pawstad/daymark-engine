package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type stubSessionVerifier struct {
	sessions map[string]AuthenticatedUser
}

func (s *stubSessionVerifier) VerifySession(_ context.Context, rawToken string) (AuthenticatedUser, error) {
	u, ok := s.sessions[rawToken]
	if !ok {
		return AuthenticatedUser{}, apperrors.Unauthorized("invalid session")
	}
	return u, nil
}

type stubCSRFVerifier struct {
	valid map[uuid.UUID]string
}

func (s *stubCSRFVerifier) VerifyCSRF(sessionID uuid.UUID, token string) bool {
	return token != "" && s.valid[sessionID] == token
}

func TestAuthenticate_BearerMutationSucceedsWithoutCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.New()
	sessionID := uuid.New()
	verifier := &stubSessionVerifier{
		sessions: map[string]AuthenticatedUser{
			"mobile-tok": {UserID: userID, SessionID: sessionID, ClientType: "mobile"},
		},
	}

	r := gin.New()
	r.Use(RequestID(), Authenticate(verifier, &stubCSRFVerifier{}, nil))
	r.PATCH("/me", func(c *gin.Context) {
		u, ok := CurrentUser(c)
		if !ok || u.UserID != userID || u.SessionID != sessionID || u.ClientType != "mobile" {
			t.Fatalf("unexpected CurrentUser: ok=%v user=%+v", ok, u)
		}
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPatch, "/me", nil)
	req.Header.Set("Authorization", "Bearer mobile-tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for Bearer mutation without CSRF, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestAuthenticate_CookieMutationRejectsMissingOrCrossSessionCSRF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sessionA := uuid.New()
	sessionB := uuid.New()
	userA := uuid.New()

	verifier := &stubSessionVerifier{
		sessions: map[string]AuthenticatedUser{
			"cookie-a": {UserID: userA, SessionID: sessionA, ClientType: "web"},
		},
	}
	csrf := &stubCSRFVerifier{
		valid: map[uuid.UUID]string{
			sessionA: "csrf-for-a",
			sessionB: "csrf-for-b",
		},
	}

	r := gin.New()
	r.Use(RequestID(), Authenticate(verifier, csrf, nil))
	r.GET("/me", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.PATCH("/me", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/logout", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.PUT("/prefs", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.DELETE("/sessions/1", func(c *gin.Context) { c.Status(http.StatusOK) })

	// Safe GET succeeds with cookie and no CSRF header.
	reqGet := httptest.NewRequest(http.MethodGet, "/me", nil)
	reqGet.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "cookie-a"})
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("cookie GET without CSRF: expected 200, got %d", wGet.Code)
	}

	// Mutating requests fail 403 FORBIDDEN when CSRF is missing or belongs to another session.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		csrf   string
	}{
		{"PATCH missing CSRF", http.MethodPatch, "/me", ""},
		{"POST cross-session CSRF", http.MethodPost, "/logout", "csrf-for-b"},
		{"PUT missing CSRF", http.MethodPut, "/prefs", ""},
		{"DELETE invalid CSRF", http.MethodDelete, "/sessions/1", "tampered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "cookie-a"})
			if tc.csrf != "" {
				req.Header.Set(CSRFHeaderName, tc.csrf)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d (%s)", w.Code, w.Body.String())
			}
			var env response.ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal 403 failed: %v", err)
			}
			if env.Error.Code != apperrors.CodeForbidden || env.Error.RequestID == "" {
				t.Fatalf("unexpected 403 envelope: %+v", env)
			}
		})
	}

	// Mutating request with matching CSRF succeeds.
	reqOK := httptest.NewRequest(http.MethodPatch, "/me", nil)
	reqOK.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "cookie-a"})
	reqOK.Header.Set(CSRFHeaderName, "csrf-for-a")
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("cookie PATCH with valid CSRF: expected 200, got %d", wOK.Code)
	}
}

func TestAuthenticate_MissingOrInvalidCredentialsReturn401WithRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verifier := &stubSessionVerifier{
		sessions: map[string]AuthenticatedUser{
			"cookie-ok": {UserID: uuid.New(), SessionID: uuid.New(), ClientType: "web"},
		},
	}

	r := gin.New()
	r.Use(RequestID(), Authenticate(verifier, &stubCSRFVerifier{}, nil))
	r.GET("/me", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, tc := range []struct {
		name   string
		header string
		cookie string
	}{
		{"missing credentials", "", ""},
		{"invalid bearer", "Bearer wrong-token", ""},
		{"empty bearer token", "Bearer   ", ""},
		{"malformed auth scheme", "Basic dXNlcjpwYXNz", ""},
		{"invalid bearer does not fall back to valid cookie", "Bearer wrong-token", "cookie-ok"},
		{"empty cookie", "", "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/me", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tc.cookie})
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", w.Code)
			}
			var env response.ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal 401 failed: %v", err)
			}
			if env.Error.Code != apperrors.CodeUnauthorized || env.Error.RequestID == "" {
				t.Fatalf("unexpected 401 envelope: %+v", env)
			}
		})
	}
}

func TestRequireOwner_EnforcesAuthenticationAndOwnership(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ownerID := uuid.New()
	otherID := uuid.New()

	t.Run("unauthenticated returns 401", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestID())
		r.GET("/res", func(c *gin.Context) {
			if !RequireOwner(c, ownerID, nil) {
				return
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/res", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("mismatched owner returns 403", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestID(), func(c *gin.Context) {
			setCurrentUser(c, AuthenticatedUser{UserID: otherID, SessionID: uuid.New(), ClientType: "mobile"})
			c.Next()
		})
		r.GET("/res", func(c *gin.Context) {
			if !RequireOwner(c, ownerID, nil) {
				return
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/res", nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", w.Code)
		}
	})

	t.Run("nil resource owner returns 403", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestID(), func(c *gin.Context) {
			setCurrentUser(c, AuthenticatedUser{UserID: ownerID, SessionID: uuid.New(), ClientType: "mobile"})
			c.Next()
		})
		r.GET("/res", func(c *gin.Context) {
			if !RequireOwner(c, uuid.Nil, nil) {
				return
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/res", nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for uuid.Nil owner, got %d", w.Code)
		}
	})

	t.Run("matching owner succeeds 200", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestID(), func(c *gin.Context) {
			setCurrentUser(c, AuthenticatedUser{UserID: ownerID, SessionID: uuid.New(), ClientType: "mobile"})
			c.Next()
		})
		r.GET("/res", func(c *gin.Context) {
			if !RequireOwner(c, ownerID, nil) {
				return
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/res", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})
}

func TestAuthenticate_RejectsMismatchedSessionTransport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	verifier := &stubSessionVerifier{
		sessions: map[string]AuthenticatedUser{
			"web-tok":    {UserID: uuid.New(), SessionID: uuid.New(), ClientType: "web"},
			"mobile-tok": {UserID: uuid.New(), SessionID: uuid.New(), ClientType: "mobile"},
		},
	}

	r := gin.New()
	r.Use(RequestID(), Authenticate(verifier, &stubCSRFVerifier{}, nil))
	r.GET("/me", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.PATCH("/me", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, tc := range []struct {
		name   string
		method string
		header string
		cookie string
	}{
		{"web session sent as Bearer GET", http.MethodGet, "Bearer web-tok", ""},
		{"web session sent as Bearer PATCH", http.MethodPatch, "Bearer web-tok", ""},
		{"mobile session sent as Cookie GET", http.MethodGet, "", "mobile-tok"},
		{"mobile session sent as Cookie PATCH", http.MethodPatch, "", "mobile-tok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/me", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tc.cookie})
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 for mismatched transport, got %d (%s)", w.Code, w.Body.String())
			}
			var env response.ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal 401 failed: %v", err)
			}
			if env.Error.Code != apperrors.CodeUnauthorized || env.Error.RequestID == "" {
				t.Fatalf("unexpected 401 envelope: %+v", env)
			}
		})
	}
}
