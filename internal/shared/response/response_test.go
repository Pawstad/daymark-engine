package response

import (
	"bytes"
	"encoding/json"
	stderrors "errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

func TestFail_SanitizesUnexpectedErrorAndIncludesRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	SetRequestID(c, "req-test-123")

	Fail(c, log, stderrors.New("SELECT * FROM users WHERE secret='leak'"))

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "SELECT") {
		t.Fatalf("SQL leaked into response body: %s", w.Body.String())
	}

	var env ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if env.Error.RequestID != "req-test-123" || env.Error.Code != apperrors.CodeInternal {
		t.Fatalf("unexpected error envelope: %+v", env)
	}
	if !strings.Contains(logBuf.String(), "req-test-123") {
		t.Fatalf("expected internal error log to contain request_id, got: %s", logBuf.String())
	}
}

func TestFail_WritesAppErrorDetailsWithoutInternalLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/habits", nil)
	SetRequestID(c, "req-val-456")

	Fail(c, log, apperrors.Validation("validation failed", map[string]string{"name": "is required"}))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}

	var env ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if env.Error.Code != apperrors.CodeValidation || env.Error.Details["name"] != "is required" || env.Error.RequestID != "req-val-456" {
		t.Fatalf("unexpected error envelope: %+v", env)
	}
	if logBuf.Len() != 0 {
		t.Fatalf("expected no internal error log for 4xx, got: %s", logBuf.String())
	}
}

func TestFail_GuardsNilRequestAndInvalidHTTPStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	// Intentionally leave c.Request == nil and pass HTTPStatus == 0.
	Fail(c, log, &apperrors.AppError{Code: apperrors.CodeInternal, Message: "broken status", HTTPStatus: 0})

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected fallback 500, got %d", w.Code)
	}
}

func TestSuccessHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("OK", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		OK(c, map[string]string{"status": "ok"})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"data":{"status":"ok"}`) {
			t.Fatalf("unexpected OK response: %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("OKWithMeta", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		OKWithMeta(c, []string{"a"}, map[string]int{"page": 1})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"meta":{"page":1}`) {
			t.Fatalf("unexpected OKWithMeta response: %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("Created", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		Created(c, map[string]string{"id": "1"})
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d", w.Code)
		}
	})

	t.Run("NoContent", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		NoContent(c)
		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", w.Code)
		}
	})
}
