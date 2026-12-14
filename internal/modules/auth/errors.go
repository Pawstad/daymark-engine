package auth

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// InvalidCredentialsMessage is the uniform client-facing 401 message returned for
	// unknown emails, wrong passwords, and locked accounts to prevent account enumeration.
	InvalidCredentialsMessage  = "invalid email or password"
	InvalidRefreshTokenMessage = "invalid or expired refresh token"
	SessionRevokedMessage      = "session expired or revoked"

	pgUniqueViolationCode = "23505"
)

var (
	ErrEmailAlreadyExists    = errors.New("email already exists")
	ErrUserNotFound          = errors.New("user not found")
	ErrSessionNotFound       = errors.New("session not found")
	ErrSessionAlreadyRotated = errors.New("session already rotated")
	ErrInvalidClientType     = errors.New("invalid client type")
	ErrInvalidEmail          = errors.New("invalid email address")
	ErrInvalidSessionExpiry  = errors.New("session expires_at must not be zero")
	ErrInvalidLockoutPolicy  = errors.New("invalid lockout policy")
)

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolationCode
}
