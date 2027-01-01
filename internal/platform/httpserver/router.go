package httpserver

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/api"
	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/middleware"
	"github.com/Pawstad/daymark-engine/internal/modules/auth"
	"github.com/Pawstad/daymark-engine/internal/modules/user"
	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	"github.com/Pawstad/daymark-engine/internal/platform/openapi"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

const swaggerUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Daymark API Docs</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" referrerpolicy="no-referrer" />
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js" referrerpolicy="no-referrer"></script>
  <script>
    window.onload = () => {
      SwaggerUIBundle({
        url: "/api/openapi.yaml",
        dom_id: "#swagger-ui",
        deepLinking: true,
        persistAuthorization: true,
        displayRequestDuration: true,
        filter: true,
        withCredentials: true,
        queryConfigEnabled: false,
      });
    };
  </script>
</body>
</html>`

type RouterDeps struct {
	Config           *config.Config
	Logger           *slog.Logger
	DB               Pinger
	Redis            Pinger
	RateLimitStore   middleware.RateLimitStore
	RateLimitMetrics *middleware.RateLimitMetrics
	Clock            clock.Clock
	AuthHandler      *auth.Handler
	UserHandler      *user.Handler
	SessionVerifier  middleware.SessionVerifier
	CSRFVerifier     middleware.CSRFVerifier
}

func NewRouter(deps RouterDeps) (*gin.Engine, error) {
	if deps.Config.App.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()

	// Disable proxy trust by default (nil) unless explicit reverse-proxy CIDRs are configured,
	// preventing X-Forwarded-For IP spoofing against rate limits.
	var trustedProxies []string
	if len(deps.Config.App.TrustedProxies) > 0 {
		trustedProxies = deps.Config.App.TrustedProxies
	}
	if err := r.SetTrustedProxies(trustedProxies); err != nil {
		return nil, fmt.Errorf("configure trusted proxies: %w", err)
	}

	r.Use(
		gin.Recovery(),
		middleware.RequestID(),
		middleware.SecurityHeaders(deps.Config.App.IsProduction()),
		middleware.RequestLogger(deps.Logger),
		middleware.CORS(deps.Config.App.CORSAllowedOrigins),
		middleware.RateLimit(deps.RateLimitStore, deps.Logger, middleware.RateLimitConfig{
			Scope:   "global",
			Limit:   120,
			Window:  time.Minute,
			Policy:  middleware.RateLimitFailOpenWithFallback,
			Clock:   deps.Clock,
			Metrics: deps.RateLimitMetrics,
		}),
	)

	authRL := middleware.RateLimit(deps.RateLimitStore, deps.Logger, middleware.RateLimitConfig{
		Scope:   "auth",
		Limit:   10,
		Window:  15 * time.Minute,
		Policy:  middleware.RateLimitFailOpenWithFallback,
		Clock:   deps.Clock,
		Metrics: deps.RateLimitMetrics,
	})
	authMW := middleware.Authenticate(deps.SessionVerifier, deps.CSRFVerifier, deps.Logger)

	composite := &CompositeHandler{
		Health: NewHealthHandler(deps.DB, deps.Redis),
		Auth:   deps.AuthHandler,
		User:   deps.UserHandler,
		Logger: deps.Logger,
	}

	openapi.RegisterHandlersWithOptions(r, composite, openapi.GinServerOptions{
		Middlewares: []openapi.MiddlewareFunc{
			authEndpointsRateLimitMiddleware(authRL),
			openAPIRouteAuthMiddleware(authMW),
		},
		ErrorHandler: func(c *gin.Context, err error, statusCode int) {
			if statusCode >= http.StatusBadRequest && statusCode < http.StatusInternalServerError {
				response.Fail(c, deps.Logger, apperrors.Validation("invalid request parameters", nil))
				return
			}
			response.Fail(c, deps.Logger, err)
		},
	})

	if deps.Config.App.SwaggerEnabled && !deps.Config.App.IsProduction() {
		r.GET("/api/openapi.yaml", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Data(http.StatusOK, "application/yaml; charset=utf-8", api.OpenAPISpec)
		})
		r.GET("/api/docs", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(swaggerUIHTML))
		})
	}

	return r, nil
}
