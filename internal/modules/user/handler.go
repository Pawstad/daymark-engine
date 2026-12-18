package user

import (
	"log/slog"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/middleware"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
	"github.com/Pawstad/daymark-engine/internal/shared/validation"
)

type Handler struct {
	svc *Service
	log *slog.Logger
}

func NewHandler(svc *Service, log *slog.Logger) *Handler {
	return &Handler{svc: svc, log: log}
}

func (h *Handler) GetMe(c *gin.Context) {
	caller, ok := middleware.CurrentUser(c)
	if !ok {
		response.Fail(c, h.log, apperrors.Unauthorized("authentication required"))
		return
	}

	profile, err := h.svc.GetProfile(c.Request.Context(), caller.UserID)
	if err != nil {
		response.Fail(c, h.log, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, toProfileResponse(profile))
}

func (h *Handler) PatchMe(c *gin.Context) {
	caller, ok := middleware.CurrentUser(c)
	if !ok {
		response.Fail(c, h.log, apperrors.Unauthorized("authentication required"))
		return
	}

	var req UpdateProfileRequest
	if err := validation.DecodeStrictJSON(c.Request.Body, &req, 0); err != nil {
		response.Fail(c, h.log, err)
		return
	}

	profile, err := h.svc.UpdateProfile(c.Request.Context(), caller.UserID, UpdateProfileInput{
		DisplayName: req.DisplayName,
		Timezone:    req.Timezone,
	})
	if err != nil {
		response.Fail(c, h.log, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, toProfileResponse(profile))
}
