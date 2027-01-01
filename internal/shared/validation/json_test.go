package validation

import (
	"net/http"
	"strings"
	"testing"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

func TestDecodeStrictJSON(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	t.Run("decodes valid single JSON object", func(t *testing.T) {
		var dst payload
		if err := DecodeStrictJSON(strings.NewReader(`{"name":"Alice"}`), &dst, 0); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if dst.Name != "Alice" {
			t.Fatalf("got %q, want Alice", dst.Name)
		}
	})

	for _, tc := range []struct {
		name        string
		body        string
		nilBody     bool
		maxBytes    int64
		wantMessage string
	}{
		{"nil body", "", true, 0, "invalid request body"},
		{"empty body", "", false, 0, "invalid request body"},
		{"null body rejected", "null", false, 0, "invalid request body"},
		{"array body rejected", "[]", false, 0, "invalid request body"},
		{"malformed JSON", `{"name":`, false, 0, "invalid request body"},
		{"unknown field rejected", `{"name":"Alice","email_verified":true}`, false, 0, "invalid request body"},
		{"trailing JSON object rejected", `{"name":"Alice"}{"name":"Bob"}`, false, 0, "invalid request body"},
		{"trailing garbage rejected", `{"name":"Alice"} junk`, false, 0, "invalid request body"},
		{"oversized body rejected", `{"name":"` + strings.Repeat("a", 64) + `"}`, false, 32, "request body exceeds maximum allowed size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dst payload
			var err error
			if tc.nilBody {
				err = DecodeStrictJSON(nil, &dst, tc.maxBytes)
			} else {
				err = DecodeStrictJSON(strings.NewReader(tc.body), &dst, tc.maxBytes)
			}
			appErr, ok := apperrors.AsAppError(err)
			if !ok || appErr.HTTPStatus != http.StatusBadRequest || appErr.Code != apperrors.CodeValidation {
				t.Fatalf("expected 400 VALIDATION_ERROR, got %v", err)
			}
			if appErr.Message != tc.wantMessage {
				t.Fatalf("expected message %q, got %q", tc.wantMessage, appErr.Message)
			}
		})
	}

	t.Run("exact maxBytes boundary succeeds", func(t *testing.T) {
		body := `{"name":"Alice"}`
		var dst payload
		if err := DecodeStrictJSON(strings.NewReader(body), &dst, int64(len(body))); err != nil {
			t.Fatalf("expected exact-boundary body to succeed, got %v", err)
		}
		if dst.Name != "Alice" {
			t.Fatalf("got %q, want Alice", dst.Name)
		}
	})
}
