package middleware

import (
	"log/slog"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

// RequireOwner enforces that the authenticated caller matches resourceOwnerID.
// Returns false after writing a 401/403 ErrorEnvelope if access is denied.
func RequireOwner(c *gin.Context, resourceOwnerID uuid.UUID, log *slog.Logger) bool {
	user, ok := CurrentUser(c)
	if !ok {
		response.Fail(c, log, apperrors.Unauthorized("authentication required"))
		return false
	}
	if resourceOwnerID == uuid.Nil || user.UserID != resourceOwnerID {
		response.Fail(c, log, apperrors.Forbidden("you do not have permission to access this resource"))
		return false
	}
	return true
}
