package auth

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/middleware"
)

type CookieConfig struct {
	Secure bool
	Domain string
}

func setSessionCookie(c *gin.Context, cfg CookieConfig, rawToken string, maxAgeSeconds int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     middleware.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Domain:   cfg.Domain,
		MaxAge:   maxAgeSeconds,
		Secure:   cfg.Secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookie(c *gin.Context, cfg CookieConfig) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     middleware.SessionCookieName,
		Value:    "",
		Path:     "/",
		Domain:   cfg.Domain,
		MaxAge:   -1,
		Secure:   cfg.Secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}
