package httpserver

import (
	"context"
	"log/slog"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/middleware"
	"github.com/Pawstad/daymark-engine/internal/modules/auth"
	"github.com/Pawstad/daymark-engine/internal/modules/user"
	"github.com/Pawstad/daymark-engine/internal/platform/openapi"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

// SessionVerifierAdapter adapts *auth.Service to middleware.SessionVerifier without
// coupling internal/middleware to internal/modules/auth.
type SessionVerifierAdapter struct {
	Service *auth.Service
}

func (a SessionVerifierAdapter) VerifySession(ctx context.Context, rawToken string) (middleware.AuthenticatedUser, error) {
	v, err := a.Service.VerifySession(ctx, rawToken)
	if err != nil {
		return middleware.AuthenticatedUser{}, err
	}
	return middleware.AuthenticatedUser{
		UserID:     v.UserID,
		SessionID:  v.SessionID,
		FamilyID:   v.FamilyID,
		ClientType: string(v.ClientType),
	}, nil
}

// CompositeHandler implements openapi.ServerInterface by delegating each operation
// to its owning module handler without coupling modules to each other.
type CompositeHandler struct {
	Health *HealthHandler
	Auth   *auth.Handler
	User   *user.Handler
	Logger *slog.Logger
}

var _ openapi.ServerInterface = (*CompositeHandler)(nil)

func (h *CompositeHandler) GetHealth(c *gin.Context) { h.Health.GetHealth(c) }

func (h *CompositeHandler) PostAuthRegister(c *gin.Context) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.Register(c)
}

func (h *CompositeHandler) PostAuthLogin(c *gin.Context) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.Login(c)
}

func (h *CompositeHandler) PostAuthRefresh(c *gin.Context) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.Refresh(c)
}

func (h *CompositeHandler) PostAuthLogout(c *gin.Context) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.Logout(c)
}

func (h *CompositeHandler) PostAuthLogoutAll(c *gin.Context) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.LogoutAll(c)
}

func (h *CompositeHandler) GetAuthSessions(c *gin.Context) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.ListSessions(c)
}

func (h *CompositeHandler) DeleteAuthSession(c *gin.Context, sessionId string) {
	if !h.requireHandler(c, h.Auth != nil) {
		return
	}
	h.Auth.RevokeSession(c, sessionId)
}

func (h *CompositeHandler) GetMe(c *gin.Context) {
	if !h.requireHandler(c, h.User != nil) {
		return
	}
	h.User.GetMe(c)
}

func (h *CompositeHandler) PatchMe(c *gin.Context) {
	if !h.requireHandler(c, h.User != nil) {
		return
	}
	h.User.PatchMe(c)
}

func (h *CompositeHandler) requireHandler(c *gin.Context, ok bool) bool {
	if !ok {
		response.Fail(c, h.Logger, apperrors.ServiceUnavailable("handler not configured"))
		return false
	}
	return true
}

// openAPIRouteAuthMiddleware enforces middleware.Authenticate on every registered
// OpenAPI route except explicitly allowlisted public routes (fail-closed by default).
func openAPIRouteAuthMiddleware(authMW gin.HandlerFunc) openapi.MiddlewareFunc {
	return func(c *gin.Context) {
		switch c.FullPath() {
		case "/api/v1/healthz",
			"/api/v1/auth/register",
			"/api/v1/auth/login",
			"/api/v1/auth/refresh":
			return
		}
		authMW(c)
	}
}

// authEndpointsRateLimitMiddleware applies the stricter auth rate limit exclusively
// to public credential endpoints (/register, /login, /refresh) without throttling /healthz.
func authEndpointsRateLimitMiddleware(authRL gin.HandlerFunc) openapi.MiddlewareFunc {
	return func(c *gin.Context) {
		switch c.FullPath() {
		case "/api/v1/auth/register", "/api/v1/auth/login", "/api/v1/auth/refresh":
			authRL(c)
		}
	}
}
