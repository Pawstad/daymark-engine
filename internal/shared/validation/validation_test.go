package validation

import (
	"testing"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

func TestStruct_UsesJSONFieldNames(t *testing.T) {
	type payload struct {
		HabitName string `json:"habit_name" validate:"required,min=3"`
		Email     string `json:"email" validate:"required,email"`
		Frequency string `json:"frequency" validate:"oneof=daily weekly"`
	}

	err := Struct(payload{
		HabitName: "",
		Email:     "not-an-email",
		Frequency: "yearly",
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
}

func TestStruct_ValidPayloadReturnsNil(t *testing.T) {
	type payload struct {
		HabitName string `json:"habit_name" validate:"required,min=3,max=50"`
	}

	if err := Struct(payload{HabitName: "Read 20 pages"}); err != nil {
		t.Fatalf("expected nil error for valid payload, got %v", err)
	}
}
