package httpserver

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/platform/openapi"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type Pinger interface {
	Ping(ctx context.Context) error
}

type HealthHandler struct {
	db    Pinger
	redis Pinger
}

func NewHealthHandler(db, redis Pinger) *HealthHandler {
	return &HealthHandler{db: db, redis: redis}
}

// GetHealth implements openapi.ServerInterface.
func (h *HealthHandler) GetHealth(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	dbStatus := openapi.DependencyStatusOk
	redisStatus := openapi.DependencyStatusOk
	overall := openapi.HealthStatusOk
	httpCode := http.StatusOK

	if h.db == nil || h.db.Ping(ctx) != nil {
		dbStatus = openapi.DependencyStatusDown
		overall = openapi.HealthStatusDegraded
		httpCode = http.StatusServiceUnavailable
	}
	if h.redis == nil || h.redis.Ping(ctx) != nil {
		redisStatus = openapi.DependencyStatusDown
		overall = openapi.HealthStatusDegraded
		httpCode = http.StatusServiceUnavailable
	}

	payload := openapi.HealthResponse{
		Status: overall,
		Dependencies: openapi.HealthDependencies{
			Database: dbStatus,
			Redis:    redisStatus,
		},
	}

	c.JSON(httpCode, response.DataEnvelope{Data: payload})
}
