package validation

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-playground/validator/v10"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

var (
	once     sync.Once
	instance *validator.Validate
)

func getValidator() *validator.Validate {
	once.Do(func() {
		v := validator.New()
		v.RegisterTagNameFunc(func(fld reflect.StructField) string {
			name := strings.SplitN(fld.Tag.Get("json"), ",", 2)[0]
			if name == "-" || name == "" {
				return fld.Name
			}
			return name
		})
		instance = v
	})
	return instance
}

func Struct(s any) error {
	err := getValidator().Struct(s)
	if err == nil {
		return nil
	}

	var valErrs validator.ValidationErrors
	if !errors.As(err, &valErrs) {
		// Non-ValidationErrors (e.g. *validator.InvalidValidationError for nil/non-struct)
		// indicate a caller/programming bug rather than invalid client input.
		return apperrors.Internal(err)
	}

	details := make(map[string]string, len(valErrs))
	for _, fe := range valErrs {
		details[fieldPath(fe)] = formatTagMessage(fe)
	}
	return apperrors.Validation("validation failed", details)
}

// IsEmail validates a single email string using the shared validator/v10 email rule.
func IsEmail(raw string) bool {
	return getValidator().Var(raw, "required,email") == nil
}

// FieldError constructs a standard 400 VALIDATION_ERROR for a single field.
func FieldError(field, message string) *apperrors.AppError {
	return apperrors.Validation("validation failed", map[string]string{
		field: message,
	})
}

// NormalizeTimezone trims raw, falls back when blank, and validates an IANA timezone name.
func NormalizeTimezone(raw, fallback string) (string, error) {
	tz := strings.TrimSpace(raw)
	if tz == "" {
		return fallback, nil
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return "", FieldError("timezone", "must be a valid IANA timezone")
	}
	return tz, nil
}

// NormalizeDisplayName trims raw and checks optional/required presence and rune length bounds.
func NormalizeDisplayName(raw string, maxRunes int, required bool) (string, error) {
	name := strings.TrimSpace(raw)
	if required && name == "" {
		return "", FieldError("display_name", "is required")
	}
	if maxRunes > 0 && utf8.RuneCountInString(name) > maxRunes {
		return "", FieldError("display_name", fmt.Sprintf("must be at most %d characters", maxRunes))
	}
	return name, nil
}

func fieldPath(fe validator.FieldError) string {
	ns := fe.Namespace()
	if _, rest, ok := strings.Cut(ns, "."); ok && rest != "" {
		return rest
	}
	return fe.Field()
}

func formatTagMessage(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return "is required"
	case "email":
		return "must be a valid email address"
	case "min":
		return "must be at least " + fe.Param()
	case "max":
		return "must be at most " + fe.Param()
	case "oneof":
		return "must be one of: " + fe.Param()
	default:
		return "failed validation rule: " + fe.Tag()
	}
}
