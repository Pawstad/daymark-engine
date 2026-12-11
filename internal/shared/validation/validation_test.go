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
