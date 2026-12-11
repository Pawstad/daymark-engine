package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader(response.RequestIDHeader))
		if id == "" || len(id) > 64 {
			id = uuid.NewString()
		}
		response.SetRequestID(c, id)
		c.Next()
	}
}
