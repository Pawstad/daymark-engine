package auth

import (
	"log/slog"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/middleware"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
	"github.com/Pawstad/daymark-engine/internal/shared/validation"
)

type Handler struct {
	svc    *Service
	cookie CookieConfig
	log    *slog.Logger
}

func NewHandler(svc *Service, cookie CookieConfig, log *slog.Logger) *Handler {
	return &Handler{
		svc:    svc,
		cookie: cookie,
		log:    log,
	}
}

func (h *Handler) Register(c *gin.Context) {
	var req RegisterRequest
	if err := validation.DecodeStrictJSON(c.Request.Body, &req, 0); err != nil {
		response.Fail(c, h.log, err)
		return
	}

	res, err := h.svc.Register(c.Request.Context(), RegisterInput{
		Email:       req.Email,
		Password:    req.Password,
		DisplayName: req.DisplayName,
		Timezone:    req.Timezone,
		ClientType:  req.ClientType,
		UserAgent:   c.Request.UserAgent(),
		IPAddress:   c.ClientIP(),
	})
	if err != nil {
		response.Fail(c, h.log, err)
		return
	}

	c.Header("Cache-Control", "no-store")
	if res.ClientType == ClientTypeWeb {
		setSessionCookie(c, h.cookie, res.AccessToken, int(res.ExpiresIn))
	}
	response.Created(c, toAuthResponse(res))
}

func (h *Handler) Login(c *gin.Context) {
	var req LoginRequest
	if err := validation.DecodeStrictJSON(c.Request.Body, &req, 0); err != nil {
		response.Fail(c, h.log, err)
		return
	}

	res, err := h.svc.Login(c.Request.Context(), LoginInput{
		Email:      req.Email,
		Password:   req.Password,
		ClientType: req.ClientType,
		UserAgent:  c.Request.UserAgent(),
		IPAddress:  c.ClientIP(),
	})
	if err != nil {
		response.Fail(c, h.log, err)
		return
	}

	c.Header("Cache-Control", "no-store")
	if res.ClientType == ClientTypeWeb {
		setSessionCookie(c, h.cookie, res.AccessToken, int(res.ExpiresIn))
	}
	response.OK(c, toAuthResponse(res))
}

func (h *Handler) Refresh(c *gin.Context) {
	var req RefreshRequest
	if err := validation.DecodeStrictJSON(c.Request.Body, &req, 0); err != nil {
		response.Fail(c, h.log, err)
		return
	}

	res, err := h.svc.Refresh(c.Request.Context(), RefreshInput{
		RefreshToken: req.RefreshToken,
		UserAgent:    c.Request.UserAgent(),
		IPAddress:    c.ClientIP(),
	})
	if err != nil {
		response.Fail(c, h.log, err)
		return
	}

	c.Header("Cache-Control", "no-store")
	response.OK(c, toAuthResponse(res))
}

func (h *Handler) Logout(c *gin.Context) {
	caller, ok := middleware.CurrentUser(c)
	if !ok {
		response.Fail(c, h.log, apperrors.Unauthorized("authentication required"))
		return
	}

	if err := h.svc.Logout(c.Request.Context(), caller.UserID, caller.SessionID); err != nil {
		response.Fail(c, h.log, err)
		return
	}
	if caller.ClientType == string(ClientTypeWeb) {
		clearSessionCookie(c, h.cookie)
	}
	response.NoContent(c)
}

func (h *Handler) LogoutAll(c *gin.Context) {
	caller, ok := middleware.CurrentUser(c)
	if !ok {
		response.Fail(c, h.log, apperrors.Unauthorized("authentication required"))
		return
	}

	if err := h.svc.LogoutAll(c.Request.Context(), caller.UserID); err != nil {
		response.Fail(c, h.log, err)
		return
	}
	if caller.ClientType == string(ClientTypeWeb) {
		clearSessionCookie(c, h.cookie)
	}
	response.NoContent(c)
}

func (h *Handler) ListSessions(c *gin.Context) {
	caller, ok := middleware.CurrentUser(c)
	if !ok {
		response.Fail(c, h.log, apperrors.Unauthorized("authentication required"))
		return
	}

	items, err := h.svc.ListActiveSessions(c.Request.Context(), caller.UserID, caller.SessionID)
	if err != nil {
		response.Fail(c, h.log, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, toSessionItemResponses(items))
}

func (h *Handler) RevokeSession(c *gin.Context, sessionID string) {
	caller, ok := middleware.CurrentUser(c)
	if !ok {
		response.Fail(c, h.log, apperrors.Unauthorized("authentication required"))
		return
	}

	parsedID, err := uuid.Parse(sessionID)
	if err != nil {
		response.Fail(c, h.log, validation.FieldError("session_id", "must be a valid UUID"))
		return
	}

	if err := h.svc.RevokeSession(c.Request.Context(), caller.UserID, parsedID); err != nil {
		response.Fail(c, h.log, err)
		return
	}
	if parsedID == caller.SessionID && caller.ClientType == string(ClientTypeWeb) {
		clearSessionCookie(c, h.cookie)
	}
	response.NoContent(c)
}
