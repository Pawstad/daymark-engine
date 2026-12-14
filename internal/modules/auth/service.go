package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

const (
	defaultAccessTokenTTL    = 15 * time.Minute
	defaultRefreshTokenTTL   = 720 * time.Hour
	defaultMaxFailedAttempts = 5
	defaultLockoutDuration   = 15 * time.Minute
)

type ServiceConfig struct {
	AccessTokenTTL    time.Duration
	RefreshTokenTTL   time.Duration
	WebSessionTTL     time.Duration
	MaxFailedAttempts int
	LockoutDuration   time.Duration
}

func ServiceConfigFromConfig(cfg config.AuthConfig) ServiceConfig {
	return ServiceConfig{
		AccessTokenTTL:    cfg.AccessTokenTTL,
		RefreshTokenTTL:   cfg.RefreshTokenTTL,
		WebSessionTTL:     cfg.RefreshTokenTTL,
		MaxFailedAttempts: defaultMaxFailedAttempts,
		LockoutDuration:   defaultLockoutDuration,
	}
}

func (c ServiceConfig) withDefaults() ServiceConfig {
	if c.AccessTokenTTL <= 0 {
		c.AccessTokenTTL = defaultAccessTokenTTL
	}
	if c.RefreshTokenTTL <= 0 {
		c.RefreshTokenTTL = defaultRefreshTokenTTL
	}
	if c.WebSessionTTL <= 0 {
		c.WebSessionTTL = c.RefreshTokenTTL
	}
	if c.MaxFailedAttempts <= 0 {
		c.MaxFailedAttempts = defaultMaxFailedAttempts
	}
	if c.LockoutDuration <= 0 {
		c.LockoutDuration = defaultLockoutDuration
	}
	return c
}

type ServiceDeps struct {
	Repo   AuthRepository
	Hasher *Argon2Hasher
	CSRF   *CSRFSigner
	Cache  SessionCache
	Clock  clock.Clock
	Logger *slog.Logger
	Config ServiceConfig
}

type RegisterInput struct {
	Email       string
	Password    string
	DisplayName string
	Timezone    string
	ClientType  ClientType
	UserAgent   string
	IPAddress   string
}

type LoginInput struct {
	Email      string
	Password   string
	ClientType ClientType
	UserAgent  string
	IPAddress  string
}

type RefreshInput struct {
	RefreshToken string
	UserAgent    string
	IPAddress    string
}

type AuthResult struct {
	User         *AuthbossUser
	SessionID    uuid.UUID
	ClientType   ClientType
	AccessToken  string
	RefreshToken string
	CSRFToken    string
	ExpiresAt    time.Time
	ExpiresIn    int64
}

// LogValue masks raw tokens for both value and pointer logging.
func (r AuthResult) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("client_type", string(r.ClientType)),
		slog.Time("expires_at", r.ExpiresAt),
		slog.String("access_token", "[REDACTED]"),
		slog.String("refresh_token", "[REDACTED]"),
		slog.String("csrf_token", "[REDACTED]"),
	)
}

// Service orchestrates Daymark's hybrid Authboss v3 Web (Cookie+CSRF) & Mobile (Bearer+Refresh) flows.
type Service struct {
	repo     AuthRepository
	hasher   *Argon2Hasher
	csrf     *CSRFSigner
	sessions *sessionCacheStore
	issuer   *sessionIssuer
	clk      clock.Clock
	log      *slog.Logger
	cfg      ServiceConfig
}

func NewService(deps ServiceDeps) *Service {
	clk := deps.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	log := deps.Logger
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg := deps.Config.withDefaults()
	sessions := newSessionCacheStore(deps.Cache, log)

	return &Service{
		repo:     deps.Repo,
		hasher:   deps.Hasher,
		csrf:     deps.CSRF,
		sessions: sessions,
		issuer: &sessionIssuer{
			repo:     deps.Repo,
			csrf:     deps.CSRF,
			sessions: sessions,
			clk:      clk,
			log:      log,
			cfg:      cfg,
		},
		clk: clk,
		log: log,
		cfg: cfg,
	}
}

// Register creates an unconfirmed user + profile atomically and issues a hybrid session.
func (s *Service) Register(ctx context.Context, in RegisterInput) (*AuthResult, error) {
	v, err := validateRegisterInput(in)
	if err != nil {
		return nil, err
	}

	passwordHash, err := s.hasher.HashContext(ctx, in.Password)
	if err != nil {
		return nil, mapHasherError(err)
	}

	user, err := s.repo.CreateUserWithProfile(ctx, CreateUserWithProfileParams{
		UserID:       uuid.New(),
		Email:        v.email,
		PasswordHash: passwordHash,
		DisplayName:  v.displayName,
		Timezone:     v.timezone,
		CreatedAt:    s.clk.Now().UTC(),
	})
	if err != nil {
		if errors.Is(err, ErrEmailAlreadyExists) {
			return nil, apperrors.Conflict("an account with this email already exists")
		}
		return nil, apperrors.Internal(err)
	}

	res, err := s.issuer.Issue(ctx, user, v.clientType, uuid.New(), in.UserAgent, in.IPAddress)
	if err != nil {
		return nil, err
	}

	s.log.InfoContext(ctx, "auth.registered",
		slog.String("user_id", user.ID.String()),
		slog.String("client_type", string(v.clientType)),
	)
	return res, nil
}

// Login authenticates credentials with uniform 401 responses, dummy Argon2id timing equalization,
// atomic PostgreSQL lockout, transparent parameter upgrades, and immediate MVP unconfirmed login.
func (s *Service) Login(ctx context.Context, in LoginInput) (*AuthResult, error) {
	clientType, err := validateClientType(in.ClientType)
	if err != nil {
		return nil, err
	}

	email := NormalizeEmail(in.Email)
	if email == "" || len(email) > maxEmailLength {
		return nil, s.rejectWithDummyHash(ctx, "invalid_email", slog.String("ip_address", in.IPAddress))
	}

	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, s.rejectWithDummyHash(ctx, "unknown_email", slog.String("ip_address", in.IPAddress))
		}
		return nil, apperrors.Internal(err)
	}

	now := s.clk.Now().UTC()
	if user.IsLocked(now) {
		return nil, s.rejectWithDummyHash(ctx, "account_locked",
			slog.String("user_id", user.ID.String()),
			slog.Time("locked_until", user.LockedUntil),
		)
	}

	if err := s.hasher.CompareContext(ctx, user.PasswordHash, in.Password); err != nil {
		if errors.Is(err, ErrHasherBusy) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, mapHasherError(err)
		}
		s.recordFailedAttempt(ctx, user.ID, now)
		return nil, apperrors.Unauthorized(InvalidCredentialsMessage)
	}

	if user.AttemptCount > 0 || !user.LockedUntil.IsZero() {
		if err := s.repo.ResetLoginAttempts(ctx, user.ID, now); err != nil {
			return nil, apperrors.Internal(err)
		}
		user.AttemptCount = 0
		user.LockedUntil = time.Time{}
	}

	s.upgradePasswordHashIfNeeded(ctx, user, in.Password, now)

	res, err := s.issuer.Issue(ctx, user, clientType, uuid.New(), in.UserAgent, in.IPAddress)
	if err != nil {
		return nil, err
	}

	s.log.InfoContext(ctx, "auth.login_succeeded",
		slog.String("user_id", user.ID.String()),
		slog.String("client_type", string(clientType)),
	)
	return res, nil
}

// Refresh rotates a mobile session's access + refresh tokens atomically in the same family_id.
// Replaying an already-rotated token immediately revokes the entire session family.
func (s *Service) Refresh(ctx context.Context, in RefreshInput) (*AuthResult, error) {
	rawRefresh := strings.TrimSpace(in.RefreshToken)
	if rawRefresh == "" {
		return nil, apperrors.Unauthorized(InvalidRefreshTokenMessage)
	}

	sess, err := s.repo.GetSessionByRefreshHash(ctx, HashToken(rawRefresh))
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return nil, apperrors.Unauthorized(InvalidRefreshTokenMessage)
		}
		return nil, apperrors.Internal(err)
	}

	now := s.clk.Now().UTC()
	if sess.IsRotated() {
		s.issuer.RevokeFamilyOnReuse(ctx, sess, now)
		return nil, apperrors.Unauthorized(InvalidRefreshTokenMessage)
	}
	if sess.IsRevoked() || sess.IsRefreshExpired(now) || sess.ClientType != ClientTypeMobile {
		return nil, apperrors.Unauthorized(InvalidRefreshTokenMessage)
	}

	user, err := s.repo.GetUserByID(ctx, sess.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, apperrors.Unauthorized(InvalidRefreshTokenMessage)
		}
		return nil, apperrors.Internal(err)
	}

	return s.issuer.Rotate(ctx, sess, user, in.UserAgent, in.IPAddress, now)
}

// VerifySession resolves an opaque access/session token via Redis cache-aside with PostgreSQL fallback.
func (s *Service) VerifySession(ctx context.Context, rawAccessToken string) (*VerifiedSession, error) {
	if strings.TrimSpace(rawAccessToken) == "" {
		return nil, apperrors.Unauthorized("authentication required")
	}

	accessHash := HashToken(rawAccessToken)
	now := s.clk.Now().UTC()

	if cached, hit, err := s.sessions.Get(ctx, accessHash, now); err != nil {
		return nil, err
	} else if hit {
		return cached, nil
	}

	sess, err := s.repo.GetSessionByAccessHash(ctx, accessHash)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return nil, apperrors.Unauthorized(SessionRevokedMessage)
		}
		return nil, apperrors.Internal(err)
	}
	if sess.IsRevoked() || sess.IsRotated() || sess.IsExpired(now) {
		return nil, apperrors.Unauthorized(SessionRevokedMessage)
	}

	verified := toVerifiedSession(sess)
	s.sessions.Set(ctx, accessHash, verified, now)
	return &verified, nil
}

// VerifyCSRF validates an HMAC-SHA256 CSRF token bound to sessionID.
func (s *Service) VerifyCSRF(sessionID uuid.UUID, csrfToken string) bool {
	if s.csrf == nil {
		return false
	}
	return s.csrf.Verify(sessionID, csrfToken)
}

// Logout revokes the caller's current session idempotently and evicts its Redis cache entry.
func (s *Service) Logout(ctx context.Context, userID, sessionID uuid.UUID) error {
	accessHash, err := s.repo.RevokeSessionByIDAndUser(ctx, sessionID, userID, s.clk.Now().UTC())
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return nil
		}
		return apperrors.Internal(err)
	}
	s.sessions.Evict(ctx, accessHash)
	return nil
}

// LogoutAll revokes every active session belonging to userID and evicts all cached entries.
func (s *Service) LogoutAll(ctx context.Context, userID uuid.UUID) error {
	hashes, err := s.repo.RevokeAllUserSessions(ctx, userID, s.clk.Now().UTC())
	if err != nil {
		return apperrors.Internal(err)
	}
	s.sessions.Evict(ctx, hashes...)
	s.log.InfoContext(ctx, "auth.logout_all",
		slog.String("user_id", userID.String()),
		slog.Int("revoked_count", len(hashes)),
	)
	return nil
}

// RevokeSession revokes one specific session owned by actorUserID (IDOR-safe).
func (s *Service) RevokeSession(ctx context.Context, actorUserID, targetSessionID uuid.UUID) error {
	accessHash, err := s.repo.RevokeSessionByIDAndUser(ctx, targetSessionID, actorUserID, s.clk.Now().UTC())
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return apperrors.NotFound("session not found")
		}
		return apperrors.Internal(err)
	}
	s.sessions.Evict(ctx, accessHash)
	return nil
}

// ListActiveSessions returns safe metadata for all active sessions of userID.
func (s *Service) ListActiveSessions(ctx context.Context, userID, currentSessionID uuid.UUID) ([]SessionSummary, error) {
	items, err := s.repo.ListActiveSessionsByUser(ctx, userID, s.clk.Now().UTC())
	if err != nil {
		return nil, apperrors.Internal(err)
	}
	for i := range items {
		items[i].IsCurrent = items[i].ID == currentSessionID
	}
	return items, nil
}

func (s *Service) rejectWithDummyHash(ctx context.Context, reason string, attrs ...any) error {
	if err := s.hasher.DummyCompare(ctx); err != nil {
		return mapHasherError(err)
	}
	logAttrs := append([]any{slog.String("reason", reason)}, attrs...)
	s.log.WarnContext(ctx, "auth.login_failed", logAttrs...)
	return apperrors.Unauthorized(InvalidCredentialsMessage)
}

func (s *Service) recordFailedAttempt(ctx context.Context, userID uuid.UUID, now time.Time) {
	state, err := s.repo.RecordFailedLoginAttempt(
		ctx,
		userID,
		now,
		s.cfg.MaxFailedAttempts,
		now.Add(s.cfg.LockoutDuration),
	)
	if err != nil {
		s.log.ErrorContext(ctx, "auth.lockout_record_failed",
			slog.String("user_id", userID.String()),
			slog.String("error", err.Error()),
		)
		return
	}

	s.log.WarnContext(ctx, "auth.login_failed",
		slog.String("user_id", userID.String()),
		slog.String("reason", "invalid_password"),
		slog.Int("attempt_count", state.AttemptCount),
	)
	if !state.LockedUntil.IsZero() && state.LockedUntil.After(now) {
		s.log.WarnContext(ctx, "auth.account_locked",
			slog.String("user_id", userID.String()),
			slog.Int("attempt_count", state.AttemptCount),
			slog.Time("locked_until", state.LockedUntil),
		)
	}
}

func (s *Service) upgradePasswordHashIfNeeded(ctx context.Context, user *AuthbossUser, rawPassword string, now time.Time) {
	needsRehash, err := s.hasher.NeedsRehash(user.PasswordHash)
	if err != nil || !needsRehash {
		return
	}
	upgradedHash, err := s.hasher.HashContext(ctx, rawPassword)
	if err != nil {
		return
	}
	if err := s.repo.UpdatePasswordHash(ctx, user.ID, upgradedHash, now); err != nil {
		s.log.WarnContext(ctx, "auth.password_rehash_update_failed",
			slog.String("user_id", user.ID.String()),
			slog.String("error", err.Error()),
		)
		return
	}
	user.PasswordHash = upgradedHash
}
