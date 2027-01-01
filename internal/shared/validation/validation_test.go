package validation

import (
	"net/http"
	"testing"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

func TestStruct_UsesJSONFieldNamesAndNestedPaths(t *testing.T) {
	type item struct {
		Name string `json:"name" validate:"required,max=10"`
	}
	type payload struct {
		HabitName string `json:"habit_name" validate:"required,min=3"`
		Email     string `json:"email" validate:"required,email"`
		Frequency string `json:"frequency" validate:"oneof=daily weekly"`
		Internal  string `json:"-" validate:"required"`
		Items     []item `json:"items" validate:"dive"`
	}

	err := Struct(payload{
		HabitName: "",
		Email:     "not-an-email",
		Frequency: "yearly",
		Internal:  "",
		Items: []item{
			{Name: ""},
			{Name: "way-too-long-name"},
		},
	})

	appErr, ok := apperrors.AsAppError(err)
	if !ok || appErr.Code != apperrors.CodeValidation {
		t.Fatalf("expected validation AppError, got %v", err)
	}
	if appErr.Details["habit_name"] != "is required" {
		t.Fatalf("expected json field key 'habit_name', got %+v", appErr.Details)
	}
	if appErr.Details["email"] != "must be a valid email address" {
		t.Fatalf("expected email error message, got %+v", appErr.Details)
	}
	if appErr.Details["frequency"] != "must be one of: daily weekly" {
		t.Fatalf("expected oneof error message, got %+v", appErr.Details)
	}
	if appErr.Details["Internal"] != "is required" {
		t.Fatalf("expected json:\"-\" field to fall back to Go name 'Internal', got %+v", appErr.Details)
	}
	if appErr.Details["items[0].name"] != "is required" || appErr.Details["items[1].name"] != "must be at most 10" {
		t.Fatalf("expected distinct nested paths without collision, got %+v", appErr.Details)
	}
}

func TestStruct_ValidPayloadReturnsNil(t *testing.T) {
	type payload struct {
		HabitName string `json:"habit_name" validate:"required,min=3,max=50"`
	}

	if err := Struct(payload{HabitName: "Read 20 pages"}); err != nil {
		t.Fatalf("expected nil error for valid payload, got %v", err)
	}
}

func TestStruct_NonStructReturnsInternalError(t *testing.T) {
	err := Struct(nil)
	appErr, ok := apperrors.AsAppError(err)
	if !ok || appErr.Code != apperrors.CodeInternal || appErr.HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("expected 500 INTERNAL_ERROR for nil input, got %+v", err)
	}
}

func TestIsEmail(t *testing.T) {
	valid := []string{
		"alice@daymark.app",
		"alice.smith+tag@sub.daymark.app",
	}
	for _, addr := range valid {
		if !IsEmail(addr) {
			t.Errorf("IsEmail(%q) = false, want true", addr)
		}
	}

	invalid := []string{
		"",
		"not-an-email",
		"Alice <alice@daymark.app>",
		"alice@localhost",
		"alice@[127.0.0.1]",
		"alice@127.0.0.1",
		"alice @daymark.app",
		"alice@.daymark.app",
	}
	for _, addr := range invalid {
		if IsEmail(addr) {
			t.Errorf("IsEmail(%q) = true, want false", addr)
		}
	}
}

func TestNormalizeTimezone(t *testing.T) {
	if got, err := NormalizeTimezone("  ", "UTC"); err != nil || got != "UTC" {
		t.Fatalf("NormalizeTimezone(blank) = (%q, %v), want (\"UTC\", nil)", got, err)
	}
	if got, err := NormalizeTimezone(" Asia/Jakarta ", "UTC"); err != nil || got != "Asia/Jakarta" {
		t.Fatalf("NormalizeTimezone(Asia/Jakarta) = (%q, %v), want (\"Asia/Jakarta\", nil)", got, err)
	}

	_, err := NormalizeTimezone("Mars/Olympus", "UTC")
	appErr, ok := apperrors.AsAppError(err)
	if !ok || appErr.Code != apperrors.CodeValidation || appErr.Details["timezone"] == "" {
		t.Fatalf("expected validation error on timezone, got %v", err)
	}
}

func TestNormalizeDisplayName(t *testing.T) {
	if got, err := NormalizeDisplayName("  Alice  ", 100, false); err != nil || got != "Alice" {
		t.Fatalf("NormalizeDisplayName(Alice) = (%q, %v), want (\"Alice\", nil)", got, err)
	}
	if got, err := NormalizeDisplayName("   ", 100, false); err != nil || got != "" {
		t.Fatalf("optional blank display name = (%q, %v), want (\"\", nil)", got, err)
	}

	_, err := NormalizeDisplayName("   ", 100, true)
	appErr, ok := apperrors.AsAppError(err)
	if !ok || appErr.Code != apperrors.CodeValidation || appErr.Details["display_name"] == "" {
		t.Fatalf("expected validation error for required blank display_name, got %v", err)
	}

	_, err = NormalizeDisplayName("123456", 5, false)
	appErr, ok = apperrors.AsAppError(err)
	if !ok || appErr.Code != apperrors.CodeValidation || appErr.Details["display_name"] == "" {
		t.Fatalf("expected validation error for oversized display_name, got %v", err)
	}
}

func TestFieldError(t *testing.T) {
	err := FieldError("client_type", "must be one of: web mobile")
	if err.HTTPStatus != http.StatusBadRequest || err.Code != apperrors.CodeValidation || err.Details["client_type"] != "must be one of: web mobile" {
		t.Fatalf("unexpected FieldError: %+v", err)
	}
}
