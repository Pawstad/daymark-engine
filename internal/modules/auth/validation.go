package auth

import (
	"context"
	"errors"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/validation"
)

const maxDisplayNameLength = 100

type normalizedRegisterInput struct {
	email       string
	clientType  ClientType
	displayName string
	timezone    string
}

func validateRegisterInput(in RegisterInput) (normalizedRegisterInput, error) {
	email := NormalizeEmail(in.Email)
	if err := ValidateEmail(email); err != nil {
		return normalizedRegisterInput{}, validation.FieldError("email", "must be a valid email address")
	}

	clientType, err := validateClientType(in.ClientType)
	if err != nil {
		return normalizedRegisterInput{}, err
	}

	if err := ValidatePasswordPolicy(in.Password); err != nil {
		return normalizedRegisterInput{}, validation.FieldError("password", err.Error())
	}

	displayName, err := validation.NormalizeDisplayName(in.DisplayName, maxDisplayNameLength, false)
	if err != nil {
		return normalizedRegisterInput{}, err
	}

	tz, err := validation.NormalizeTimezone(in.Timezone, defaultUserTimezone)
	if err != nil {
		return normalizedRegisterInput{}, err
	}

	return normalizedRegisterInput{
		email:       email,
		clientType:  clientType,
		displayName: displayName,
		timezone:    tz,
	}, nil
}

func validateClientType(raw ClientType) (ClientType, error) {
	ct, err := ParseClientType(string(raw))
	if err != nil {
		return "", validation.FieldError("client_type", "must be one of: web mobile")
	}
	return ct, nil
}

func mapHasherError(err error) error {
	if errors.Is(err, ErrHasherBusy) {
		return apperrors.ServiceUnavailable("authentication service is temporarily busy, please retry")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apperrors.Internal(err)
}
