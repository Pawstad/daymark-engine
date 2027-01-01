package errors

import (
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestInternalError_DoesNotSerializeUnderlyingError(t *testing.T) {
	raw := stderrors.New("pq: password authentication failed for user postgres")
	appErr := Internal(raw)

	b, err := json.Marshal(appErr)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if strings.Contains(string(b), "postgres") {
		t.Fatalf("internal error leaked into JSON: %s", string(b))
	}
	if !stderrors.Is(appErr, raw) {
		t.Fatal("expected errors.Is to match wrapped error")
	}
	if appErr.HTTPStatus != http.StatusInternalServerError || appErr.Code != CodeInternal {
		t.Fatalf("unexpected status/code: %d / %s", appErr.HTTPStatus, appErr.Code)
	}
}

func TestConstructors_MapExpectedHTTPStatusAndCode(t *testing.T) {
	cases := []struct {
		name       string
		err        *AppError
		wantCode   Code
		wantStatus int
	}{
		{"validation", Validation("bad input", map[string]string{"name": "is required"}), CodeValidation, http.StatusBadRequest},
		{"unauthorized", Unauthorized("missing token"), CodeUnauthorized, http.StatusUnauthorized},
		{"forbidden", Forbidden("not owner"), CodeForbidden, http.StatusForbidden},
		{"not found", NotFound("habit not found"), CodeNotFound, http.StatusNotFound},
		{"conflict", Conflict("duplicate completion"), CodeConflict, http.StatusConflict},
		{"business rule", BusinessRule("max 2 active habits"), CodeBusinessRule, http.StatusUnprocessableEntity},
		{"rate limited", RateLimited("slow down"), CodeRateLimited, http.StatusTooManyRequests},
		{"internal", Internal(stderrors.New("boom")), CodeInternal, http.StatusInternalServerError},
		{"service unavailable", ServiceUnavailable("auth backend temporarily busy"), CodeServiceUnavailable, http.StatusServiceUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err.Code != tc.wantCode {
				t.Fatalf("got code %q, want %q", tc.err.Code, tc.wantCode)
			}
			if tc.err.HTTPStatus != tc.wantStatus {
				t.Fatalf("got status %d, want %d", tc.err.HTTPStatus, tc.wantStatus)
			}

			wrapped := fmt.Errorf("context: %w", tc.err)
			got, ok := AsAppError(wrapped)
			if !ok || got.Code != tc.wantCode {
				t.Fatalf("AsAppError failed on wrapped error: ok=%v got=%+v", ok, got)
			}
		})
	}
}

func TestEdgeCases_TypedNilAndClonedDetails(t *testing.T) {
	var typedNil *AppError
	var err error = typedNil
	if got, ok := AsAppError(err); ok || got != nil {
		t.Fatalf("expected typed nil *AppError to return (nil, false), got (%v, %v)", got, ok)
	}

	src := map[string]string{"name": "is required"}
	valErr := Validation("bad input", src)
	src["name"] = "mutated"
	if valErr.Details["name"] != "is required" {
		t.Fatalf("expected details map to be cloned, got %+v", valErr.Details)
	}
}
