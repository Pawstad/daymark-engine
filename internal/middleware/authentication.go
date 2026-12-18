package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

const (
	SessionCookieName = "daymark_session"
	CSRFHeaderName    = "X-CSRF-Token"

	currentUserContextKey = "daymark_current_user"
)

// AuthenticatedUser holds the verified caller identity stored in Gin context.
type AuthenticatedUser struct {
	UserID     uuid.UUID
	SessionID  uuid.UUID
	FamilyID   uuid.UUID
	ClientType string
}

// SessionVerifier is the narrow consumer-defined contract satisfied by auth.Service via an adapter.
type SessionVerifier interface {
	VerifySession(ctx context.Context, rawToken string) (AuthenticatedUser, error)
}

// CSRFVerifier verifies a session-bound HMAC-SHA256 CSRF token for cookie-authenticated mutations.
type CSRFVerifier interface {
	VerifyCSRF(sessionID uuid.UUID, csrfToken string) bool
}

// CurrentUser extracts the authenticated caller from Gin context.
func CurrentUser(c *gin.Context) (AuthenticatedUser, bool) {
	val, exists := c.Get(currentUserContextKey)
	if !exists {
		return AuthenticatedUser{}, false
	}
	u, ok := val.(AuthenticatedUser)
	return u, ok && u.UserID != uuid.Nil
}

func setCurrentUser(c *gin.Context, u AuthenticatedUser) {
	c.Set(currentUserContextKey, u)
}

// Authenticate verifies either an Authorization Bearer token (Mobile) or the HTTP-only
// daymark_session cookie (Web, enforcing X-CSRF-Token on mutating HTTP methods).
func Authenticate(verifier SessionVerifier, csrf CSRFVerifier, log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if verifier == nil {
			response.Fail(c, log, apperrors.Unauthorized("authentication required"))
			return
		}

		rawToken, viaCookie, ok := extractAuthCredential(c)
		if !ok {
			response.Fail(c, log, apperrors.Unauthorized("authentication required"))
			return
		}

		user, err := verifier.VerifySession(c.Request.Context(), rawToken)
		if err != nil {
			response.Fail(c, log, err)
			return
		}

		if (viaCookie && user.ClientType != "web") || (!viaCookie && user.ClientType != "mobile") {
			response.Fail(c, log, apperrors.Unauthorized("invalid session"))
			return
		}

		if viaCookie && isMutatingMethod(c.Request.Method) {
			csrfToken := strings.TrimSpace(c.GetHeader(CSRFHeaderName))
			if csrf == nil || !csrf.VerifyCSRF(user.SessionID, csrfToken) {
				response.Fail(c, log, apperrors.Forbidden("invalid or missing CSRF token"))
				return
			}
		}

		setCurrentUser(c, user)
		c.Next()
	}
}

func extractAuthCredential(c *gin.Context) (rawToken string, viaCookie bool, ok bool) {
	if authHeader := strings.TrimSpace(c.GetHeader("Authorization")); authHeader != "" {
		scheme, token, found := strings.Cut(authHeader, " ")
		if !found || !strings.EqualFold(scheme, "Bearer") {
			return "", false, false
		}
		token = strings.TrimSpace(token)
		if token == "" {
			return "", false, false
		}
		return token, false, true
	}

	cookieVal, err := c.Cookie(SessionCookieName)
	if err != nil {
		return "", false, false
	}
	cookieVal = strings.TrimSpace(cookieVal)
	if cookieVal == "" {
		return "", false, false
	}
	return cookieVal, true, true
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}
