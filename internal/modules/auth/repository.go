package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pawstad/daymark-engine/internal/platform/database"
	"github.com/Pawstad/daymark-engine/internal/platform/database/sqlc"
)

const (
	defaultUserTimezone      = "UTC"
	maxSessionUserAgentBytes = 512
	maxSessionIPAddressBytes = 64
)

// AuthRepository defines persistence operations owned by the auth module.
type AuthRepository interface {
	CreateUserWithProfile(ctx context.Context, params CreateUserWithProfileParams) (*AuthbossUser, error)
	GetUserByEmail(ctx context.Context, email string) (*AuthbossUser, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (*AuthbossUser, error)
	UpdateUserAuthState(ctx context.Context, user *AuthbossUser, updatedAt time.Time) (*AuthbossUser, error)
	RecordFailedLoginAttempt(ctx context.Context, userID uuid.UUID, now time.Time, maxAttempts int, lockUntil time.Time) (FailedLoginState, error)
	ResetLoginAttempts(ctx context.Context, userID uuid.UUID, updatedAt time.Time) error
	UpdatePasswordHash(ctx context.Context, userID uuid.UUID, passwordHash string, updatedAt time.Time) error

	CreateSession(ctx context.Context, params CreateSessionParams) (*Session, error)
	GetSessionByAccessHash(ctx context.Context, accessTokenHash string) (*Session, error)
	GetSessionByRefreshHash(ctx context.Context, refreshTokenHash string) (*Session, error)
	RotateSession(ctx context.Context, params RotateSessionParams) (*Session, error)
	RevokeSessionByIDAndUser(ctx context.Context, sessionID, userID uuid.UUID, revokedAt time.Time) (string, error)
	RevokeSessionFamily(ctx context.Context, familyID uuid.UUID, revokedAt time.Time) ([]string, error)
	RevokeAllUserSessions(ctx context.Context, userID uuid.UUID, revokedAt time.Time) ([]string, error)
	DeleteExpiredSessions(ctx context.Context, now, revokedBefore time.Time) (int64, error)
	ListActiveSessionsByUser(ctx context.Context, userID uuid.UUID, now time.Time) ([]SessionSummary, error)
}

// PostgresRepository implements AuthRepository using pgxpool, database.WithTx, and sqlc.
type PostgresRepository struct {
	queries sqlc.Querier
	runInTx func(ctx context.Context, fn func(sqlc.Querier) error) error
}

var _ AuthRepository = (*PostgresRepository)(nil)

func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	q := sqlc.New(pool)
	return &PostgresRepository{
		queries: q,
		runInTx: func(ctx context.Context, fn func(sqlc.Querier) error) error {
			return database.WithTx(ctx, pool, func(tx pgx.Tx) error {
				return fn(q.WithTx(tx))
			})
		},
	}
}

func (r *PostgresRepository) CreateUserWithProfile(ctx context.Context, params CreateUserWithProfileParams) (*AuthbossUser, error) {
	userID := params.UserID
	if userID == uuid.Nil {
		userID = uuid.New()
	}
	email := NormalizeEmail(params.Email)
	tz := strings.TrimSpace(params.Timezone)
	if tz == "" {
		tz = defaultUserTimezone
	}
	createdAt := requiredPgTimestamptz(params.CreatedAt)

	var created sqlc.User
	err := r.runInTx(ctx, func(qtx sqlc.Querier) error {
		u, err := qtx.CreateUser(ctx, sqlc.CreateUserParams{
			ID:           userID,
			Email:        email,
			PasswordHash: params.PasswordHash,
			CreatedAt:    createdAt,
		})
		if err != nil {
			if isUniqueViolation(err) {
				return ErrEmailAlreadyExists
			}
			return fmt.Errorf("create user: %w", err)
		}

		if _, err := qtx.CreateUserProfile(ctx, sqlc.CreateUserProfileParams{
			UserID:      u.ID,
			DisplayName: strings.TrimSpace(params.DisplayName),
			Timezone:    tz,
			CreatedAt:   createdAt,
		}); err != nil {
			return fmt.Errorf("create user profile: %w", err)
		}

		created = u
		return nil
	})
	if err != nil {
		return nil, err
	}

	return userFromSQLC(created), nil
}

func (r *PostgresRepository) GetUserByEmail(ctx context.Context, email string) (*AuthbossUser, error) {
	row, err := r.queries.GetUserByEmail(ctx, NormalizeEmail(email))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by email: %w", err)
	}
	return userFromSQLC(row), nil
}

func (r *PostgresRepository) GetUserByID(ctx context.Context, id uuid.UUID) (*AuthbossUser, error) {
	row, err := r.queries.GetUserByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return userFromSQLC(row), nil
}

func (r *PostgresRepository) UpdateUserAuthState(ctx context.Context, u *AuthbossUser, updatedAt time.Time) (*AuthbossUser, error) {
	row, err := r.queries.UpdateUserAuthState(ctx, sqlc.UpdateUserAuthStateParams{
		ID:              u.ID,
		PasswordHash:    u.PasswordHash,
		Confirmed:       u.Confirmed,
		ConfirmSelector: toPgText(u.ConfirmSelector),
		ConfirmVerifier: toPgText(u.ConfirmVerifier),
		RecoverSelector: toPgText(u.RecoverSelector),
		RecoverVerifier: toPgText(u.RecoverVerifier),
		RecoverExpiry:   toPgTimestamptz(u.RecoverExpiry),
		AttemptCount:    int32(u.AttemptCount),
		LastAttempt:     toPgTimestamptz(u.LastAttempt),
		LockedUntil:     toPgTimestamptz(u.LockedUntil),
		UpdatedAt:       requiredPgTimestamptz(updatedAt),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("update user auth state: %w", err)
	}
	return userFromSQLC(row), nil
}

func (r *PostgresRepository) RecordFailedLoginAttempt(
	ctx context.Context,
	userID uuid.UUID,
	now time.Time,
	maxAttempts int,
	lockUntil time.Time,
) (FailedLoginState, error) {
	if maxAttempts <= 0 || lockUntil.IsZero() {
		return FailedLoginState{}, ErrInvalidLockoutPolicy
	}
	row, err := r.queries.RecordFailedLoginAttempt(ctx, sqlc.RecordFailedLoginAttemptParams{
		Now:         requiredPgTimestamptz(now),
		MaxAttempts: int32(maxAttempts),
		LockUntil:   requiredPgTimestamptz(lockUntil),
		ID:          userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return FailedLoginState{}, ErrUserNotFound
		}
		return FailedLoginState{}, fmt.Errorf("record failed login attempt: %w", err)
	}

	return FailedLoginState{
		UserID:       row.ID,
		AttemptCount: int(row.AttemptCount),
		LastAttempt:  fromPgTimestamptz(row.LastAttempt),
		LockedUntil:  fromPgTimestamptz(row.LockedUntil),
	}, nil
}

func (r *PostgresRepository) ResetLoginAttempts(ctx context.Context, userID uuid.UUID, updatedAt time.Time) error {
	if err := r.queries.ResetLoginAttempts(ctx, sqlc.ResetLoginAttemptsParams{
		ID:        userID,
		UpdatedAt: requiredPgTimestamptz(updatedAt),
	}); err != nil {
		return fmt.Errorf("reset login attempts: %w", err)
	}
	return nil
}

func (r *PostgresRepository) UpdatePasswordHash(ctx context.Context, userID uuid.UUID, passwordHash string, updatedAt time.Time) error {
	if err := r.queries.UpdateUserPasswordHash(ctx, sqlc.UpdateUserPasswordHashParams{
		ID:           userID,
		PasswordHash: passwordHash,
		UpdatedAt:    requiredPgTimestamptz(updatedAt),
	}); err != nil {
		return fmt.Errorf("update user password hash: %w", err)
	}
	return nil
}

func (r *PostgresRepository) CreateSession(ctx context.Context, params CreateSessionParams) (*Session, error) {
	sqlcParams, err := toSQLCCreateSessionParams(params)
	if err != nil {
		return nil, err
	}
	row, err := r.queries.CreateSession(ctx, sqlcParams)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return sessionFromSQLC(row), nil
}

func (r *PostgresRepository) GetSessionByAccessHash(ctx context.Context, accessTokenHash string) (*Session, error) {
	if accessTokenHash == "" {
		return nil, ErrSessionNotFound
	}
	row, err := r.queries.GetSessionByAccessHash(ctx, accessTokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("get session by access hash: %w", err)
	}
	return sessionFromSQLC(row), nil
}

func (r *PostgresRepository) GetSessionByRefreshHash(ctx context.Context, refreshTokenHash string) (*Session, error) {
	if refreshTokenHash == "" {
		return nil, ErrSessionNotFound
	}
	row, err := r.queries.GetSessionByRefreshHash(ctx, toPgText(refreshTokenHash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, fmt.Errorf("get session by refresh hash: %w", err)
	}
	return sessionFromSQLC(row), nil
}

// RotateSession marks the old session rotated and inserts the replacement session atomically.
// If MarkSessionRotated affects 0 rows (concurrent rotation or prior revocation), it returns
// ErrSessionAlreadyRotated and rolls back the transaction.
func (r *PostgresRepository) RotateSession(ctx context.Context, params RotateSessionParams) (*Session, error) {
	newSessionParams, err := toSQLCCreateSessionParams(params.NewSession)
	if err != nil {
		return nil, err
	}
	rotatedAt := requiredPgTimestamptz(params.RotatedAt)

	var created sqlc.AuthSession
	err = r.runInTx(ctx, func(qtx sqlc.Querier) error {
		rowsAffected, err := qtx.MarkSessionRotated(ctx, sqlc.MarkSessionRotatedParams{
			ID:        params.OldSessionID,
			RotatedAt: rotatedAt,
		})
		if err != nil {
			return fmt.Errorf("mark session rotated: %w", err)
		}
		if rowsAffected == 0 {
			return ErrSessionAlreadyRotated
		}

		s, err := qtx.CreateSession(ctx, newSessionParams)
		if err != nil {
			return fmt.Errorf("create rotated session: %w", err)
		}
		created = s
		return nil
	})
	if err != nil {
		return nil, err
	}

	return sessionFromSQLC(created), nil
}

func (r *PostgresRepository) RevokeSessionByIDAndUser(
	ctx context.Context,
	sessionID, userID uuid.UUID,
	revokedAt time.Time,
) (string, error) {
	row, err := r.queries.RevokeSessionByIDAndUser(ctx, sqlc.RevokeSessionByIDAndUserParams{
		ID:        sessionID,
		UserID:    userID,
		RevokedAt: requiredPgTimestamptz(revokedAt),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrSessionNotFound
		}
		return "", fmt.Errorf("revoke session by id and user: %w", err)
	}
	return row.AccessTokenHash, nil
}

func (r *PostgresRepository) RevokeSessionFamily(ctx context.Context, familyID uuid.UUID, revokedAt time.Time) ([]string, error) {
	hashes, err := r.queries.RevokeSessionFamily(ctx, sqlc.RevokeSessionFamilyParams{
		FamilyID:  familyID,
		RevokedAt: requiredPgTimestamptz(revokedAt),
	})
	if err != nil {
		return nil, fmt.Errorf("revoke session family: %w", err)
	}
	return hashes, nil
}

func (r *PostgresRepository) RevokeAllUserSessions(ctx context.Context, userID uuid.UUID, revokedAt time.Time) ([]string, error) {
	hashes, err := r.queries.RevokeAllUserSessions(ctx, sqlc.RevokeAllUserSessionsParams{
		UserID:    userID,
		RevokedAt: requiredPgTimestamptz(revokedAt),
	})
	if err != nil {
		return nil, fmt.Errorf("revoke all user sessions: %w", err)
	}
	return hashes, nil
}

func (r *PostgresRepository) DeleteExpiredSessions(ctx context.Context, now, revokedBefore time.Time) (int64, error) {
	deleted, err := r.queries.DeleteExpiredSessions(ctx, sqlc.DeleteExpiredSessionsParams{
		Now:           requiredPgTimestamptz(now),
		RevokedBefore: requiredPgTimestamptz(revokedBefore),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return deleted, nil
}

func (r *PostgresRepository) ListActiveSessionsByUser(ctx context.Context, userID uuid.UUID, now time.Time) ([]SessionSummary, error) {
	rows, err := r.queries.ListActiveSessionsByUser(ctx, sqlc.ListActiveSessionsByUserParams{
		UserID:    userID,
		ExpiresAt: requiredPgTimestamptz(now),
	})
	if err != nil {
		return nil, fmt.Errorf("list active sessions by user: %w", err)
	}
	out := make([]SessionSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionSummaryFromSQLC(row))
	}
	return out, nil
}

func toSQLCCreateSessionParams(p CreateSessionParams) (sqlc.CreateSessionParams, error) {
	if p.ExpiresAt.IsZero() {
		return sqlc.CreateSessionParams{}, ErrInvalidSessionExpiry
	}
	id := p.ID
	if id == uuid.Nil {
		id = uuid.New()
	}
	familyID := p.FamilyID
	if familyID == uuid.Nil {
		familyID = uuid.New()
	}
	return sqlc.CreateSessionParams{
		ID:               id,
		UserID:           p.UserID,
		FamilyID:         familyID,
		ClientType:       string(p.ClientType),
		AccessTokenHash:  p.AccessTokenHash,
		RefreshTokenHash: toPgText(p.RefreshTokenHash),
		UserAgent:        truncateUTF8(strings.TrimSpace(p.UserAgent), maxSessionUserAgentBytes),
		IpAddress:        truncateUTF8(strings.TrimSpace(p.IPAddress), maxSessionIPAddressBytes),
		ExpiresAt:        requiredPgTimestamptz(p.ExpiresAt),
		RefreshExpiresAt: toPgTimestamptz(p.RefreshExpiresAt),
		CreatedAt:        requiredPgTimestamptz(p.CreatedAt),
	}, nil
}

// truncateUTF8 caps s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	if n == 0 && len(s) > 0 {
		_, size := utf8.DecodeRuneInString(s)
		if size <= maxBytes {
			return s[:size]
		}
		return ""
	}
	return s[:n]
}
