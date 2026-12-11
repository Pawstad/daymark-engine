package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/platform/openapi"
)

type stubPinger struct{ err error }

func (s stubPinger) Ping(_ context.Context) error { return s.err }

func TestHealthHandler_Statuses(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name      string
		db        Pinger
		redis     Pinger
		wantCode  int
		wantState openapi.HealthStatus
		wantDB    openapi.DependencyStatus
		wantRedis openapi.DependencyStatus
	}{
		{"all healthy returns 200", stubPinger{}, stubPinger{}, http.StatusOK, openapi.HealthStatusOk, openapi.DependencyStatusOk, openapi.DependencyStatusOk},
		{"db down returns 503", stubPinger{err: errors.New("db down")}, stubPinger{}, http.StatusServiceUnavailable, openapi.HealthStatusDegraded, openapi.DependencyStatusDown, openapi.DependencyStatusOk},
		{"redis down returns 503", stubPinger{}, stubPinger{err: errors.New("redis down")}, http.StatusServiceUnavailable, openapi.HealthStatusDegraded, openapi.DependencyStatusOk, openapi.DependencyStatusDown},
		{"nil pingers return 503", nil, nil, http.StatusServiceUnavailable, openapi.HealthStatusDegraded, openapi.DependencyStatusDown, openapi.DependencyStatusDown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			h := NewHealthHandler(tc.db, tc.redis)
			r.GET("/api/v1/healthz", h.GetHealth)

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil))
			if w.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d: %s", tc.wantCode, w.Code, w.Body.String())
			}

			var env struct {
				Data openapi.HealthResponse `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if env.Data.Status != tc.wantState || env.Data.Dependencies.Database != tc.wantDB || env.Data.Dependencies.Redis != tc.wantRedis {
				t.Fatalf("unexpected health payload: %+v", env.Data)
			}
		})
	}
}
