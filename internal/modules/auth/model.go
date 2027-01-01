package auth

import (
	"log/slog"
	"strings"
	"time"

	"github.com/aarondl/authboss/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Pawstad/daymark-engine/internal/platform/database/sqlc"
	"github.com/Pawstad/daymark-engine/internal/shared/validation"
)

const maxEmailLength = 254

type ClientType string

const (
	ClientTypeWeb    ClientType = "web"
	ClientTypeMobile ClientType = "mobile"
)

func (c ClientType) IsValid() bool {
	return c == ClientTypeWeb || c == ClientTypeMobile
}

func ParseClientType(raw string) (ClientType, error) {
	ct := ClientType(strings.ToLower(strings.TrimSpace(raw)))
	if !ct.IsValid() {
		return "", ErrInvalidClientType
	}
	return ct, nil
}

// NormalizeEmail trims surrounding whitespace and lowercases the address to match
// the PostgreSQL CHECK (email = lower(email)) invariant.
func NormalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ValidateEmail validates a normalized email address using the shared validator rule.
func ValidateEmail(normalized string) error {
	if len(normalized) > maxEmailLength || !validation.IsEmail(normalized) {
		return ErrInvalidEmail
	}
	return nil
}

// AuthbossUser is the domain user model implementing Authboss v3 core interfaces
// (AuthableUser, LockableUser, ConfirmableUser, RecoverableUser).
type AuthbossUser struct {
	ID              uuid.UUID
	Email           string
	PasswordHash    string
	Confirmed       bool
	ConfirmSelector string
	ConfirmVerifier string
	RecoverSelector string
	RecoverVerifier string
	RecoverExpiry   time.Time
	AttemptCount    int
	LastAttempt     time.Time
	LockedUntil     time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

var (
	_ authboss.User            = (*AuthbossUser)(nil)
	_ authboss.AuthableUser    = (*AuthbossUser)(nil)
	_ authboss.LockableUser    = (*AuthbossUser)(nil)
	_ authboss.ConfirmableUser = (*AuthbossUser)(nil)
	_ authboss.RecoverableUser = (*AuthbossUser)(nil)
)

// Authboss User & AuthableUser
func (u *AuthbossUser) GetPID() string        { return u.Email }
func (u *AuthbossUser) PutPID(pid string)     { u.Email = NormalizeEmail(pid) }
func (u *AuthbossUser) GetPassword() string   { return u.PasswordHash }
func (u *AuthbossUser) PutPassword(pw string) { u.PasswordHash = pw }

// Authboss LockableUser
func (u *AuthbossUser) GetAttemptCount() int      { return u.AttemptCount }
func (u *AuthbossUser) GetLastAttempt() time.Time { return u.LastAttempt }
func (u *AuthbossUser) GetLocked() time.Time      { return u.LockedUntil }
func (u *AuthbossUser) PutAttemptCount(n int) {
	if n < 0 {
		n = 0
	}
	u.AttemptCount = n
}
func (u *AuthbossUser) PutLastAttempt(t time.Time) { u.LastAttempt = normalizeTimeUTC(t) }
func (u *AuthbossUser) PutLocked(t time.Time)      { u.LockedUntil = normalizeTimeUTC(t) }

// Authboss ConfirmableUser
func (u *AuthbossUser) GetEmail() string              { return u.Email }
func (u *AuthbossUser) PutEmail(email string)         { u.Email = NormalizeEmail(email) }
func (u *AuthbossUser) GetConfirmed() bool            { return u.Confirmed }
func (u *AuthbossUser) PutConfirmed(confirmed bool)   { u.Confirmed = confirmed }
func (u *AuthbossUser) GetConfirmSelector() string    { return u.ConfirmSelector }
func (u *AuthbossUser) PutConfirmSelector(sel string) { u.ConfirmSelector = sel }
func (u *AuthbossUser) GetConfirmVerifier() string    { return u.ConfirmVerifier }
func (u *AuthbossUser) PutConfirmVerifier(ver string) { u.ConfirmVerifier = ver }

// Authboss RecoverableUser
func (u *AuthbossUser) GetRecoverSelector() string    { return u.RecoverSelector }
func (u *AuthbossUser) PutRecoverSelector(sel string) { u.RecoverSelector = sel }
func (u *AuthbossUser) GetRecoverVerifier() string    { return u.RecoverVerifier }
func (u *AuthbossUser) PutRecoverVerifier(ver string) { u.RecoverVerifier = ver }
func (u *AuthbossUser) GetRecoverExpiry() time.Time   { return u.RecoverExpiry }
func (u *AuthbossUser) PutRecoverExpiry(t time.Time)  { u.RecoverExpiry = normalizeTimeUTC(t) }

// IsLocked reports whether the user currently has an active lockout window at now.
func (u *AuthbossUser) IsLocked(now time.Time) bool {
	return !u.LockedUntil.IsZero() && u.LockedUntil.After(now)
}

// LogValue masks sensitive credentials and verifiers for both value and pointer logging.
func (u AuthbossUser) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("user_id", u.ID.String()),
		slog.Bool("confirmed", u.Confirmed),
		slog.Int("attempt_count", u.AttemptCount),
		slog.String("password_hash", "[REDACTED]"),
		slog.String("confirm_verifier", "[REDACTED]"),
		slog.String("recover_verifier", "[REDACTED]"),
	)
}

// FailedLoginState is returned by the atomic PostgreSQL failed-login update.
type FailedLoginState struct {
	UserID       uuid.UUID
	AttemptCount int
	LastAttempt  time.Time
	LockedUntil  time.Time
}

// Session represents a persisted web or mobile authentication session (hashes only, never raw tokens).
type Session struct {
	ID               uuid.UUID
	UserID           uuid.UUID
	FamilyID         uuid.UUID
	ClientType       ClientType
	AccessTokenHash  string
	RefreshTokenHash string
	UserAgent        string
	IPAddress        string
	ExpiresAt        time.Time
	RefreshExpiresAt time.Time
	RotatedAt        time.Time
	RevokedAt        time.Time
	CreatedAt        time.Time
}

func (s *Session) IsRevoked() bool              { return !s.RevokedAt.IsZero() }
func (s *Session) IsRotated() bool              { return !s.RotatedAt.IsZero() }
func (s *Session) IsExpired(now time.Time) bool { return !s.ExpiresAt.After(now) }
func (s *Session) IsRefreshExpired(now time.Time) bool {
	return s.RefreshExpiresAt.IsZero() || !s.RefreshExpiresAt.After(now)
}

// SessionSummary is the safe projection returned by GET /api/v1/auth/sessions (no hashes).
type SessionSummary struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	FamilyID   uuid.UUID
	ClientType ClientType
	UserAgent  string
	IPAddress  string
	ExpiresAt  time.Time
	CreatedAt  time.Time
	IsCurrent  bool
}

// VerifiedSession is cached in Redis under session:<sha256(accessToken)> and returned by VerifySession.
type VerifiedSession struct {
	SessionID  uuid.UUID  `json:"session_id"`
	UserID     uuid.UUID  `json:"user_id"`
	FamilyID   uuid.UUID  `json:"family_id"`
	ClientType ClientType `json:"client_type"`
	ExpiresAt  time.Time  `json:"expires_at"`
}

type CreateUserWithProfileParams struct {
	UserID       uuid.UUID
	Email        string
	PasswordHash string
	DisplayName  string
	Timezone     string
	CreatedAt    time.Time
}

type CreateSessionParams struct {
	ID               uuid.UUID
	UserID           uuid.UUID
	FamilyID         uuid.UUID
	ClientType       ClientType
	AccessTokenHash  string
	RefreshTokenHash string
	UserAgent        string
	IPAddress        string
	ExpiresAt        time.Time
	RefreshExpiresAt time.Time
	CreatedAt        time.Time
}

type RotateSessionParams struct {
	OldSessionID uuid.UUID
	RotatedAt    time.Time
	NewSession   CreateSessionParams
}

func normalizeTimeUTC(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

func toPgTimestamptz(t time.Time) pgtype.Timestamptz {
	if t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

// requiredPgTimestamptz guarantees non-NULL UTC timestamps for NOT NULL and
// state-transition columns (created_at, updated_at, rotated_at, revoked_at).
func requiredPgTimestamptz(t time.Time) pgtype.Timestamptz {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func fromPgTimestamptz(ts pgtype.Timestamptz) time.Time {
	if !ts.Valid {
		return time.Time{}
	}
	return ts.Time.UTC()
}

func toPgText(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

func fromPgText(t pgtype.Text) string {
	if !t.Valid {
		return ""
	}
	return t.String
}

func userFromSQLC(row sqlc.User) *AuthbossUser {
	return &AuthbossUser{
		ID:              row.ID,
		Email:           row.Email,
		PasswordHash:    row.PasswordHash,
		Confirmed:       row.Confirmed,
		ConfirmSelector: fromPgText(row.ConfirmSelector),
		ConfirmVerifier: fromPgText(row.ConfirmVerifier),
		RecoverSelector: fromPgText(row.RecoverSelector),
		RecoverVerifier: fromPgText(row.RecoverVerifier),
		RecoverExpiry:   fromPgTimestamptz(row.RecoverExpiry),
		AttemptCount:    int(row.AttemptCount),
		LastAttempt:     fromPgTimestamptz(row.LastAttempt),
		LockedUntil:     fromPgTimestamptz(row.LockedUntil),
		CreatedAt:       fromPgTimestamptz(row.CreatedAt),
		UpdatedAt:       fromPgTimestamptz(row.UpdatedAt),
	}
}

func sessionFromSQLC(row sqlc.AuthSession) *Session {
	return &Session{
		ID:               row.ID,
		UserID:           row.UserID,
		FamilyID:         row.FamilyID,
		ClientType:       ClientType(row.ClientType),
		AccessTokenHash:  row.AccessTokenHash,
		RefreshTokenHash: fromPgText(row.RefreshTokenHash),
		UserAgent:        row.UserAgent,
		IPAddress:        row.IpAddress,
		ExpiresAt:        fromPgTimestamptz(row.ExpiresAt),
		RefreshExpiresAt: fromPgTimestamptz(row.RefreshExpiresAt),
		RotatedAt:        fromPgTimestamptz(row.RotatedAt),
		RevokedAt:        fromPgTimestamptz(row.RevokedAt),
		CreatedAt:        fromPgTimestamptz(row.CreatedAt),
	}
}

func sessionSummaryFromSQLC(row sqlc.ListActiveSessionsByUserRow) SessionSummary {
	return SessionSummary{
		ID:         row.ID,
		UserID:     row.UserID,
		FamilyID:   row.FamilyID,
		ClientType: ClientType(row.ClientType),
		UserAgent:  row.UserAgent,
		IPAddress:  row.IpAddress,
		ExpiresAt:  fromPgTimestamptz(row.ExpiresAt),
		CreatedAt:  fromPgTimestamptz(row.CreatedAt),
	}
}
