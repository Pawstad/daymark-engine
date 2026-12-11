package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// CORS configures allowed origins with credentials enabled so Web HTTP-only cookies work safely.
// Wildcard "*" is intentionally ignored because Access-Control-Allow-Credentials cannot pair with "*".
func CORS(allowedOrigins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, raw := range allowedOrigins {
		origin := strings.TrimSpace(raw)
		if origin == "" || origin == "*" {
			continue
		}
		allowed[origin] = struct{}{}
	}

	return func(c *gin.Context) {
		// Always vary on Origin so caches never serve one origin's CORS headers to another.
		c.Writer.Header().Add("Vary", "Origin")

		origin := strings.TrimSpace(c.GetHeader("Origin"))
		if origin != "" {
			if _, ok := allowed[origin]; ok {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Header("Access-Control-Allow-Credentials", "true")
				c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-CSRF-Token, X-Request-ID")
				c.Header("Access-Control-Expose-Headers", "X-Request-ID, Retry-After, X-RateLimit-Limit, X-RateLimit-Remaining")
				c.Header("Access-Control-Max-Age", "600")
			}

			if c.Request.Method == http.MethodOptions {
				c.Writer.Header().Add("Vary", "Access-Control-Request-Method")
				c.Writer.Header().Add("Vary", "Access-Control-Request-Headers")
				c.AbortWithStatus(http.StatusNoContent)
				return
			}
		}

		c.Next()
	}
}
