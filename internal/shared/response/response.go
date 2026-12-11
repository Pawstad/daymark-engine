package response

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

type DataEnvelope struct {
	Data any `json:"data"`
	Meta any `json:"meta,omitempty"`
}

type ErrorBody struct {
	Code      apperrors.Code    `json:"code"`
	Message   string            `json:"message"`
	RequestID string            `json:"request_id,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
}

type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, DataEnvelope{Data: data})
}

func OKWithMeta(c *gin.Context, data any, meta any) {
	c.JSON(http.StatusOK, DataEnvelope{Data: data, Meta: meta})
}

func Created(c *gin.Context, data any) {
	c.JSON(http.StatusCreated, DataEnvelope{Data: data})
}

func NoContent(c *gin.Context) {
	c.Status(http.StatusNoContent)
	c.Writer.WriteHeaderNow()
}

// Fail writes a consistent public error JSON payload and logs internal errors safely.
func Fail(c *gin.Context, log *slog.Logger, err error) {
	reqID := GetRequestID(c)

	appErr, ok := apperrors.AsAppError(err)
	if !ok {
		appErr = apperrors.Internal(err)
	}

	status := appErr.HTTPStatus
	if status < 100 || status > 599 {
		status = http.StatusInternalServerError
	}

	if status >= http.StatusInternalServerError && log != nil {
		path := ""
		if c.Request != nil && c.Request.URL != nil {
			path = c.Request.URL.Path
		}
		log.Error("request failed with internal error",
			"request_id", reqID,
			"path", path,
			"error", err,
		)
	}

	c.AbortWithStatusJSON(status, ErrorEnvelope{
		Error: ErrorBody{
			Code:      appErr.Code,
			Message:   appErr.Message,
			RequestID: reqID,
			Details:   appErr.Details,
		},
	})
}
