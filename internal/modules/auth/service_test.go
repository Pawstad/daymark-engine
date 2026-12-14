package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/platform/cache"
	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	"github.com/Pawstad/daymark-engine/internal/platform/logger"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

// fakeAuthRepo is a concurrency-safe in-memory AuthRepository that mirrors
// PostgreSQL's atomic lockout SQL and transactional session rotation.
type fakeAuthRepo struct {
	mu                  sync.Mutex
	usersByID           map[uuid.UUID]*AuthbossUser
	usersByEmail        map[string]*AuthbossUser
	profiles            map[uuid.UUID]struct{ DisplayName, Timezone string }
	sessionsByID        map[uuid.UUID]*Session
	getUserByEmailCnt   atomic.Int64
	getSessionAccessCnt atomic.Int64
}

func newFakeAuthRepo() *fakeAuthRepo {
	return &fakeAuthRepo{
		usersByID:    make(map[uuid.UUID]*AuthbossUser),
		usersByEmail: make(map[string]*AuthbossUser),
		profiles:     make(map[uuid.UUID]struct{ DisplayName, Timezone string }),
		sessionsByID: make(map[uuid.UUID]*Session),
	}
}

func cloneUser(u *AuthbossUser) *AuthbossUser {
	cp := *u
	return &cp
}

func cloneSession(s *Session) *Session {
	cp := *s
	return &cp
}

func (r *fakeAuthRepo) CreateUserWithProfile(_ context.Context, p CreateUserWithProfileParams) (*AuthbossUser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	email := NormalizeEmail(p.Email)
	if _, exists := r.usersByEmail[email]; exists {
		return nil, ErrEmailAlreadyExists
	}
	tz := p.Timezone
	if tz == "" {
		tz = "UTC"
	}
	u := &AuthbossUser{
		ID:           p.UserID,
		Email:        email,
		PasswordHash: p.PasswordHash,
		Confirmed:    false,
		CreatedAt:    p.CreatedAt.UTC(),
		UpdatedAt:    p.CreatedAt.UTC(),
	}
	r.usersByID[u.ID] = u
	r.usersByEmail[email] = u
	r.profiles[u.ID] = struct{ DisplayName, Timezone string }{
		DisplayName: p.DisplayName,
		Timezone:    tz,
	}
	return cloneUser(u), nil
}

func (r *fakeAuthRepo) GetUserByEmail(_ context.Context, email string) (*AuthbossUser, error) {
	r.getUserByEmailCnt.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.usersByEmail[NormalizeEmail(email)]
	if !ok {
		return nil, ErrUserNotFound
	}
	return cloneUser(u), nil
}

func (r *fakeAuthRepo) GetUserByID(_ context.Context, id uuid.UUID) (*AuthbossUser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.usersByID[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	return cloneUser(u), nil
}

func (r *fakeAuthRepo) UpdateUserAuthState(_ context.Context, user *AuthbossUser, updatedAt time.Time) (*AuthbossUser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.usersByID[user.ID]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *user
	cp.UpdatedAt = updatedAt.UTC()
	r.usersByID[u.ID] = &cp
	r.usersByEmail[u.Email] = &cp
	return cloneUser(&cp), nil
}

// RecordFailedLoginAttempt mirrors db/queries/auth.sql's single atomic UPDATE ... RETURNING.
func (r *fakeAuthRepo) RecordFailedLoginAttempt(
	_ context.Context,
	userID uuid.UUID,
	now time.Time,
	maxAttempts int,
	lockUntil time.Time,
) (FailedLoginState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.usersByID[userID]
	if !ok {
		return FailedLoginState{}, ErrUserNotFound
	}
	nowUTC := now.UTC()
	if !u.LockedUntil.IsZero() && !u.LockedUntil.After(nowUTC) {
		u.AttemptCount = 1
	} else {
		u.AttemptCount++
	}
	u.LastAttempt = nowUTC
	if !u.LockedUntil.IsZero() && u.LockedUntil.After(nowUTC) {
		// keep active lock
	} else if u.AttemptCount >= maxAttempts {
		u.LockedUntil = lockUntil.UTC()
	} else {
		u.LockedUntil = time.Time{}
	}
	u.UpdatedAt = nowUTC

	return FailedLoginState{
		UserID:       u.ID,
		AttemptCount: u.AttemptCount,
		LastAttempt:  u.LastAttempt,
		LockedUntil:  u.LockedUntil,
	}, nil
}

func (r *fakeAuthRepo) ResetLoginAttempts(_ context.Context, userID uuid.UUID, updatedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if u, ok := r.usersByID[userID]; ok {
		u.AttemptCount = 0
		u.LockedUntil = time.Time{}
		u.UpdatedAt = updatedAt.UTC()
	}
	return nil
}

func (r *fakeAuthRepo) UpdatePasswordHash(_ context.Context, userID uuid.UUID, passwordHash string, updatedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.usersByID[userID]
	if !ok {
		return ErrUserNotFound
	}
	u.PasswordHash = passwordHash
	u.UpdatedAt = updatedAt.UTC()
	return nil
}

func (r *fakeAuthRepo) CreateSession(_ context.Context, p CreateSessionParams) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	s := &Session{
		ID:               p.ID,
		UserID:           p.UserID,
		FamilyID:         p.FamilyID,
		ClientType:       p.ClientType,
		AccessTokenHash:  p.AccessTokenHash,
		RefreshTokenHash: p.RefreshTokenHash,
		UserAgent:        p.UserAgent,
		IPAddress:        p.IPAddress,
		ExpiresAt:        p.ExpiresAt.UTC(),
		RefreshExpiresAt: normalizeTimeUTC(p.RefreshExpiresAt),
		CreatedAt:        p.CreatedAt.UTC(),
	}
	r.sessionsByID[s.ID] = s
	return cloneSession(s), nil
}

func (r *fakeAuthRepo) GetSessionByAccessHash(_ context.Context, accessTokenHash string) (*Session, error) {
	r.getSessionAccessCnt.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, s := range r.sessionsByID {
		if s.AccessTokenHash == accessTokenHash {
			return cloneSession(s), nil
		}
	}
	return nil, ErrSessionNotFound
}

func (r *fakeAuthRepo) GetSessionByRefreshHash(_ context.Context, refreshTokenHash string) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, s := range r.sessionsByID {
		if s.RefreshTokenHash != "" && s.RefreshTokenHash == refreshTokenHash {
			return cloneSession(s), nil
		}
	}
	return nil, ErrSessionNotFound
}

func (r *fakeAuthRepo) RotateSession(_ context.Context, p RotateSessionParams) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	old, ok := r.sessionsByID[p.OldSessionID]
	if !ok || old.IsRotated() || old.IsRevoked() {
		return nil, ErrSessionAlreadyRotated
	}
	old.RotatedAt = p.RotatedAt.UTC()
	ns := &Session{
		ID:               p.NewSession.ID,
		UserID:           p.NewSession.UserID,
		FamilyID:         p.NewSession.FamilyID,
		ClientType:       p.NewSession.ClientType,
		AccessTokenHash:  p.NewSession.AccessTokenHash,
		RefreshTokenHash: p.NewSession.RefreshTokenHash,
		UserAgent:        p.NewSession.UserAgent,
		IPAddress:        p.NewSession.IPAddress,
		ExpiresAt:        p.NewSession.ExpiresAt.UTC(),
		RefreshExpiresAt: normalizeTimeUTC(p.NewSession.RefreshExpiresAt),
		CreatedAt:        p.NewSession.CreatedAt.UTC(),
	}
	r.sessionsByID[ns.ID] = ns
	return cloneSession(ns), nil
}

func (r *fakeAuthRepo) RevokeSessionByIDAndUser(_ context.Context, sessionID, userID uuid.UUID, revokedAt time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.sessionsByID[sessionID]
	if !ok || s.UserID != userID || s.IsRevoked() {
		return "", ErrSessionNotFound
	}
	s.RevokedAt = revokedAt.UTC()
	return s.AccessTokenHash, nil
}

func (r *fakeAuthRepo) RevokeSessionFamily(_ context.Context, familyID uuid.UUID, revokedAt time.Time) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	hashes := []string{}
	for _, s := range r.sessionsByID {
		if s.FamilyID == familyID && !s.IsRevoked() {
			s.RevokedAt = revokedAt.UTC()
			hashes = append(hashes, s.AccessTokenHash)
		}
	}
	return hashes, nil
}

func (r *fakeAuthRepo) RevokeAllUserSessions(_ context.Context, userID uuid.UUID, revokedAt time.Time) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	hashes := []string{}
	for _, s := range r.sessionsByID {
		if s.UserID == userID && !s.IsRevoked() && !s.IsRotated() {
			s.RevokedAt = revokedAt.UTC()
			hashes = append(hashes, s.AccessTokenHash)
		}
	}
	return hashes, nil
}

func (r *fakeAuthRepo) DeleteExpiredSessions(_ context.Context, now, revokedBefore time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var deleted int64
	for id, s := range r.sessionsByID {
		expiredMobile := !s.RefreshExpiresAt.IsZero() && !s.RefreshExpiresAt.After(now.UTC())
		expiredWeb := s.RefreshExpiresAt.IsZero() && !s.ExpiresAt.After(now.UTC())
		oldRevoked := !s.RevokedAt.IsZero() && !s.RevokedAt.After(revokedBefore.UTC())
		if expiredMobile || expiredWeb || oldRevoked {
			delete(r.sessionsByID, id)
			deleted++
		}
	}
	return deleted, nil
}

func (r *fakeAuthRepo) ListActiveSessionsByUser(_ context.Context, userID uuid.UUID, now time.Time) ([]SessionSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := []SessionSummary{}
	for _, s := range r.sessionsByID {
		if s.UserID == userID && !s.IsRevoked() && !s.IsRotated() && s.ExpiresAt.After(now.UTC()) {
			out = append(out, SessionSummary{
				ID:         s.ID,
				UserID:     s.UserID,
				FamilyID:   s.FamilyID,
				ClientType: s.ClientType,
				UserAgent:  s.UserAgent,
				IPAddress:  s.IPAddress,
				ExpiresAt:  s.ExpiresAt,
				CreatedAt:  s.CreatedAt,
			})
		}
	}
	return out, nil
}

// fakeSessionCache simulates Redis cache-aside with optional fault injection.
type fakeSessionCache struct {
	mu      sync.Mutex
	clk     clock.Clock
	entries map[string]struct {
		val       string
		expiresAt time.Time
	}
	forceErr error
}

func newFakeSessionCache(clk clock.Clock) *fakeSessionCache {
	return &fakeSessionCache{
		clk: clk,
		entries: make(map[string]struct {
			val       string
			expiresAt time.Time
		}),
	}
}

func (c *fakeSessionCache) Get(_ context.Context, key string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.forceErr != nil {
		return "", c.forceErr
	}
	e, ok := c.entries[key]
	if !ok || !e.expiresAt.After(c.clk.Now().UTC()) {
		delete(c.entries, key)
		return "", cache.ErrCacheMiss
	}
	return e.val, nil
}

func (c *fakeSessionCache) Set(_ context.Context, key string, value any, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.forceErr != nil {
		return c.forceErr
	}
	var str string
	switch v := value.(type) {
	case string:
		str = v
	case []byte:
		str = string(v)
	default:
		return errors.New("unsupported cache value type")
	}
	c.entries[key] = struct {
		val       string
		expiresAt time.Time
	}{
		val:       str,
		expiresAt: c.clk.Now().UTC().Add(ttl),
	}
	return nil
}

func (c *fakeSessionCache) Delete(_ context.Context, keys ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.forceErr != nil {
		return c.forceErr
	}
	for _, k := range keys {
		delete(c.entries, k)
	}
	return nil
}

type authServiceFixture struct {
	svc    *Service
	repo   *fakeAuthRepo
	cache  *fakeSessionCache
	clk    *clock.FixedClock
	hasher *Argon2Hasher
	csrf   *CSRFSigner
	logBuf *bytes.Buffer
}

func newTestAuthService(t *testing.T, params Argon2Params) *authServiceFixture {
	t.Helper()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	repo := newFakeAuthRepo()
	sc := newFakeSessionCache(clk)
	hasher, err := NewArgon2Hasher(params)
	if err != nil {
		t.Fatalf("NewArgon2Hasher failed: %v", err)
	}
	csrf, err := NewCSRFSigner("test-csrf-secret-at-least-32-bytes-long")
	if err != nil {
		t.Fatalf("NewCSRFSigner failed: %v", err)
	}
	var logBuf bytes.Buffer
	log := logger.NewWithWriter(&logBuf, "debug", "test")

	svc := NewService(ServiceDeps{
		Repo:   repo,
		Hasher: hasher,
		CSRF:   csrf,
		Cache:  sc,
		Clock:  clk,
		Logger: log,
		Config: ServiceConfig{
			AccessTokenTTL:    15 * time.Minute,
			RefreshTokenTTL:   720 * time.Hour,
			WebSessionTTL:     720 * time.Hour,
			MaxFailedAttempts: 5,
			LockoutDuration:   15 * time.Minute,
		},
	})
	return &authServiceFixture{
		svc:    svc,
		repo:   repo,
		cache:  sc,
		clk:    clk,
		hasher: hasher,
		csrf:   csrf,
		logBuf: &logBuf,
	}
}

func assertAppError(t *testing.T, err error, wantStatus int, wantCode apperrors.Code) *apperrors.AppError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected AppError (%d %s), got nil", wantStatus, wantCode)
	}
	appErr, ok := apperrors.AsAppError(err)
	if !ok {
		t.Fatalf("expected *AppError, got %T: %v", err, err)
	}
	if appErr.HTTPStatus != wantStatus || appErr.Code != wantCode {
		t.Fatalf("got AppError(%d %s %q), want (%d %s)",
			appErr.HTTPStatus, appErr.Code, appErr.Message, wantStatus, wantCode)
	}
	return appErr
}

func TestService_Register_WebAndMobileInvariants(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	// Web registration: normalizes email, stores PHC hash, confirmed=false, creates profile, sets CSRF.
	webRes, err := fx.svc.Register(ctx, RegisterInput{
		Email:       "  Alice@Daymark.App ",
		Password:    "correct-horse-battery",
		DisplayName: "Alice",
		Timezone:    "Asia/Jakarta",
		ClientType:  ClientTypeWeb,
		UserAgent:   "Chrome",
		IPAddress:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("Register(web) failed: %v", err)
	}
	if webRes.User.Email != "alice@daymark.app" {
		t.Fatalf("expected normalized email, got %q", webRes.User.Email)
	}
	if webRes.User.Confirmed {
		t.Fatal("registration must never auto-verify email (Confirmed must be false)")
	}
	if !strings.HasPrefix(webRes.User.PasswordHash, "$argon2id$v=19$") ||
		strings.Contains(webRes.User.PasswordHash, "correct-horse-battery") {
		t.Fatalf("expected PHC Argon2id hash, got %q", webRes.User.PasswordHash)
	}
	if webRes.AccessToken == "" || webRes.CSRFToken == "" || webRes.RefreshToken != "" {
		t.Fatalf("web register tokens unexpected: access=%v csrf=%v refresh=%v",
			webRes.AccessToken != "", webRes.CSRFToken != "", webRes.RefreshToken != "")
	}
	if !fx.svc.VerifyCSRF(webRes.SessionID, webRes.CSRFToken) {
		t.Fatal("issued CSRF token failed verification against SessionID")
	}

	// Profile created atomically alongside user.
	prof, ok := fx.repo.profiles[webRes.User.ID]
	if !ok || prof.DisplayName != "Alice" || prof.Timezone != "Asia/Jakarta" {
		t.Fatalf("expected atomic user_profile creation, got %+v (exists=%v)", prof, ok)
	}

	// Stored session holds hashes only, never raw token.
	stored := fx.repo.sessionsByID[webRes.SessionID]
	if stored.AccessTokenHash != HashToken(webRes.AccessToken) || stored.AccessTokenHash == webRes.AccessToken {
		t.Fatal("session must store SHA-256 hash of access token, never raw token")
	}

	// Duplicate email (case-insensitive) returns 409 CONFLICT.
	_, err = fx.svc.Register(ctx, RegisterInput{
		Email:      "ALICE@DAYMARK.APP",
		Password:   "another-valid-pass",
		ClientType: ClientTypeMobile,
	})
	assertAppError(t, err, http.StatusConflict, apperrors.CodeConflict)

	// Mobile registration issues access + refresh tokens, no CSRF.
	mobRes, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "bob@daymark.app",
		Password:   "12345678", // exact 8-byte lower bound
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register(mobile) failed: %v", err)
	}
	if mobRes.AccessToken == "" || mobRes.RefreshToken == "" || mobRes.CSRFToken != "" {
		t.Fatalf("mobile register tokens unexpected: access=%v refresh=%v csrf=%v",
			mobRes.AccessToken != "", mobRes.RefreshToken != "", mobRes.CSRFToken != "")
	}

	// Validation bounds: short password (<8), long password (>72), bad email, bad timezone, bad client_type.
	_, err = fx.svc.Register(ctx, RegisterInput{Email: "c@daymark.app", Password: "short", ClientType: ClientTypeWeb})
	assertAppError(t, err, http.StatusBadRequest, apperrors.CodeValidation)

	_, err = fx.svc.Register(ctx, RegisterInput{Email: "c@daymark.app", Password: strings.Repeat("a", 73), ClientType: ClientTypeWeb})
	assertAppError(t, err, http.StatusBadRequest, apperrors.CodeValidation)

	_, err = fx.svc.Register(ctx, RegisterInput{Email: "not-an-email", Password: "valid-password", ClientType: ClientTypeWeb})
	assertAppError(t, err, http.StatusBadRequest, apperrors.CodeValidation)

	_, err = fx.svc.Register(ctx, RegisterInput{Email: "c@daymark.app", Password: "valid-password", Timezone: "Mars/Olympus", ClientType: ClientTypeWeb})
	assertAppError(t, err, http.StatusBadRequest, apperrors.CodeValidation)

	_, err = fx.svc.Register(ctx, RegisterInput{Email: "c@daymark.app", Password: "valid-password", ClientType: "desktop"})
	assertAppError(t, err, http.StatusBadRequest, apperrors.CodeValidation)
}

func TestService_Login_ImmediateUnconfirmedLoginAllowed(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	reg, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "newuser@daymark.app",
		Password:   "strong-password-123",
		ClientType: ClientTypeWeb,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if reg.User.Confirmed {
		t.Fatal("expected Confirmed=false after registration")
	}

	loginRes, err := fx.svc.Login(ctx, LoginInput{
		Email:      "NEWUSER@daymark.app",
		Password:   "strong-password-123",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("unconfirmed user login must succeed in MVP, got err: %v", err)
	}
	if loginRes.User.ID != reg.User.ID || loginRes.User.Confirmed {
		t.Fatalf("unexpected login result user: id=%s confirmed=%v", loginRes.User.ID, loginRes.User.Confirmed)
	}
}

func TestService_Login_UnknownEmailMatchesKnownUserErrorAndRunsDummyHash(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	_, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "known@daymark.app",
		Password:   "known-password-123",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	// Instrument the real Argon2id derivation function to verify dummy hash runs on unknown email.
	var derivations atomic.Int64
	realDerive := fx.hasher.deriveKey
	fx.hasher.deriveKey = func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
		derivations.Add(1)
		return realDerive(password, salt, iterations, memory, threads, keyLen)
	}

	_, unknownErr := fx.svc.Login(ctx, LoginInput{
		Email:      "unknown@daymark.app",
		Password:   "some-password-123",
		ClientType: ClientTypeMobile,
	})
	if derivations.Load() != 1 {
		t.Fatalf("expected 1 real Argon2id dummy derivation for unknown email, got %d", derivations.Load())
	}

	_, wrongPwErr := fx.svc.Login(ctx, LoginInput{
		Email:      "known@daymark.app",
		Password:   "wrong-password-123",
		ClientType: ClientTypeMobile,
	})

	uApp := assertAppError(t, unknownErr, http.StatusUnauthorized, apperrors.CodeUnauthorized)
	wApp := assertAppError(t, wrongPwErr, http.StatusUnauthorized, apperrors.CodeUnauthorized)
	if uApp.Message != InvalidCredentialsMessage || uApp.Message != wApp.Message {
		t.Fatalf("error mismatch: unknown=%q wrongPw=%q want=%q", uApp.Message, wApp.Message, InvalidCredentialsMessage)
	}
}

func TestService_Login_LockoutAfterFiveFailuresAndResetAfterWindow(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	reg, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "locked@daymark.app",
		Password:   "valid-pass-1234",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	// 5 consecutive wrong passwords lock the account for 15 minutes.
	for i := 1; i <= 5; i++ {
		_, err := fx.svc.Login(ctx, LoginInput{
			Email:      "locked@daymark.app",
			Password:   "wrong-password",
			ClientType: ClientTypeMobile,
		})
		appErr := assertAppError(t, err, http.StatusUnauthorized, apperrors.CodeUnauthorized)
		if appErr.Message != InvalidCredentialsMessage {
			t.Fatalf("attempt %d: got message %q, want %q", i, appErr.Message, InvalidCredentialsMessage)
		}
	}

	// 6th attempt with the CORRECT password while locked still returns identical 401.
	_, err = fx.svc.Login(ctx, LoginInput{
		Email:      "locked@daymark.app",
		Password:   "valid-pass-1234",
		ClientType: ClientTypeMobile,
	})
	lockedErr := assertAppError(t, err, http.StatusUnauthorized, apperrors.CodeUnauthorized)
	if lockedErr.Message != InvalidCredentialsMessage {
		t.Fatalf("locked account leaked status in message: %q", lockedErr.Message)
	}

	// Advance clock past 15m lockout window: valid login succeeds and resets attempt_count=0.
	fx.clk.Advance(15*time.Minute + time.Second)
	res, err := fx.svc.Login(ctx, LoginInput{
		Email:      "locked@daymark.app",
		Password:   "valid-pass-1234",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("login after lockout expiry failed: %v", err)
	}
	if res.User.ID != reg.User.ID {
		t.Fatalf("unexpected user id: %s", res.User.ID)
	}

	uAfter, _ := fx.repo.GetUserByID(ctx, reg.User.ID)
	if uAfter.AttemptCount != 0 || !uAfter.LockedUntil.IsZero() {
		t.Fatalf("expected attempt_count=0 and cleared lock after valid login, got count=%d locked=%v",
			uAfter.AttemptCount, uAfter.LockedUntil)
	}
}

func TestService_Login_LogsLockoutWithoutSecrets(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	secretPassword := "super-secret-password-999"
	wrongAttempt := "wrong-attempt-secret-777"
	_, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "audit@daymark.app",
		Password:   secretPassword,
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	for i := 0; i < 5; i++ {
		_, _ = fx.svc.Login(ctx, LoginInput{
			Email:      "audit@daymark.app",
			Password:   wrongAttempt,
			ClientType: ClientTypeMobile,
		})
	}

	logs := fx.logBuf.String()
	if !strings.Contains(logs, "auth.login_failed") || !strings.Contains(logs, "auth.account_locked") {
		t.Fatalf("expected structured lockout logs, got: %s", logs)
	}
	for _, secret := range []string{secretPassword, wrongAttempt, "$argon2id$"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("log output leaked secret %q: %s", secret, logs)
		}
	}
}

func TestService_Login_ConcurrentFailedLoginsLockDeterministically(t *testing.T) {
	ctx := context.Background()
	params := fastTestArgon2Params()
	params.MaxConcurrency = 8
	fx := newTestAuthService(t, params)

	reg, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "race@daymark.app",
		Password:   "valid-password-123",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	const goroutines = 5
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_, _ = fx.svc.Login(ctx, LoginInput{
				Email:      "race@daymark.app",
				Password:   "wrong-password-123",
				ClientType: ClientTypeMobile,
			})
		}()
	}
	wg.Wait()

	u, err := fx.repo.GetUserByID(ctx, reg.User.ID)
	if err != nil {
		t.Fatalf("GetUserByID failed: %v", err)
	}
	if u.AttemptCount != 5 {
		t.Fatalf("expected deterministic attempt_count=5 under concurrency, got %d", u.AttemptCount)
	}
	if !u.IsLocked(fx.clk.Now()) {
		t.Fatal("expected account to be locked after 5 concurrent failed attempts")
	}
}

func TestService_Login_UpgradesOldArgon2HashTransparently(t *testing.T) {
	ctx := context.Background()
	oldParams := fastTestArgon2Params()
	oldHasher, err := NewArgon2Hasher(oldParams)
	if err != nil {
		t.Fatalf("NewArgon2Hasher(old) failed: %v", err)
	}
	oldHash, err := oldHasher.HashContext(ctx, "upgrade-me-password")
	if err != nil {
		t.Fatalf("old hash failed: %v", err)
	}

	newParams := fastTestArgon2Params()
	newParams.MemoryKiB = 2048
	newParams.Iterations = 2
	fx := newTestAuthService(t, newParams)

	userID := uuid.New()
	_, err = fx.repo.CreateUserWithProfile(ctx, CreateUserWithProfileParams{
		UserID:       userID,
		Email:        "upgrade@daymark.app",
		PasswordHash: oldHash,
		CreatedAt:    fx.clk.Now(),
	})
	if err != nil {
		t.Fatalf("seed user failed: %v", err)
	}

	if _, err := fx.svc.Login(ctx, LoginInput{
		Email:      "upgrade@daymark.app",
		Password:   "upgrade-me-password",
		ClientType: ClientTypeWeb,
	}); err != nil {
		t.Fatalf("Login with old hash failed: %v", err)
	}

	updated, err := fx.repo.GetUserByID(ctx, userID)
	if err != nil {
		t.Fatalf("GetUserByID failed: %v", err)
	}
	if updated.PasswordHash == oldHash {
		t.Fatal("expected stored password hash to be transparently upgraded")
	}
	needs, err := fx.hasher.NeedsRehash(updated.PasswordHash)
	if err != nil || needs {
		t.Fatalf("upgraded hash still needs rehash (needs=%v err=%v)", needs, err)
	}
}

func TestService_HasherSaturation_Returns503ServiceUnavailable(t *testing.T) {
	ctx := context.Background()
	params := fastTestArgon2Params()
	params.MaxConcurrency = 1
	params.AcquireTimeout = 25 * time.Millisecond
	fx := newTestAuthService(t, params)

	// Block the single hashing slot so incoming Register & Login hit ErrHasherBusy.
	started := make(chan struct{})
	release := make(chan struct{})
	realDerive := fx.hasher.deriveKey
	var once sync.Once
	fx.hasher.deriveKey = func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
		once.Do(func() {
			close(started)
			<-release
		})
		return realDerive(password, salt, iterations, memory, threads, keyLen)
	}

	done := make(chan error, 1)
	go func() {
		_, err := fx.hasher.HashContext(ctx, "occupying-slot-1")
		done <- err
	}()
	<-started

	_, regErr := fx.svc.Register(ctx, RegisterInput{
		Email:      "busy@daymark.app",
		Password:   "valid-password-123",
		ClientType: ClientTypeWeb,
	})
	assertAppError(t, regErr, http.StatusServiceUnavailable, apperrors.CodeServiceUnavailable)

	_, loginErr := fx.svc.Login(ctx, LoginInput{
		Email:      "busy@daymark.app",
		Password:   "valid-password-123",
		ClientType: ClientTypeWeb,
	})
	assertAppError(t, loginErr, http.StatusServiceUnavailable, apperrors.CodeServiceUnavailable)

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("occupying hash failed: %v", err)
	}
}

func TestService_Refresh_RotatesTokensAndReusedTokenRevokesEntireFamily(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	reg, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "mobile@daymark.app",
		Password:   "mobile-password-123",
		ClientType: ClientTypeMobile,
		UserAgent:  "Daymark-Flutter",
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	// Legitimate refresh rotates both tokens in the same family_id.
	fx.clk.Advance(5 * time.Minute)
	ref1, err := fx.svc.Refresh(ctx, RefreshInput{
		RefreshToken: reg.RefreshToken,
		UserAgent:    "Daymark-Flutter",
		IPAddress:    "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("Refresh #1 failed: %v", err)
	}
	if ref1.AccessToken == reg.AccessToken || ref1.RefreshToken == reg.RefreshToken {
		t.Fatal("Refresh must rotate both access and refresh tokens")
	}

	oldSess := fx.repo.sessionsByID[reg.SessionID]
	newSess := fx.repo.sessionsByID[ref1.SessionID]
	if oldSess.FamilyID != newSess.FamilyID {
		t.Fatalf("rotated session must keep same family_id: old=%s new=%s", oldSess.FamilyID, newSess.FamilyID)
	}

	// Old access token is immediately rejected; new access token verifies.
	if _, err := fx.svc.VerifySession(ctx, reg.AccessToken); err == nil {
		t.Fatal("rotated old access token should be rejected")
	}
	if _, err := fx.svc.VerifySession(ctx, ref1.AccessToken); err != nil {
		t.Fatalf("new access token should verify: %v", err)
	}

	// REUSE ATTACK: replaying the already-rotated reg.RefreshToken revokes the entire family!
	fx.clk.Advance(time.Minute)
	_, reuseErr := fx.svc.Refresh(ctx, RefreshInput{
		RefreshToken: reg.RefreshToken,
	})
	assertAppError(t, reuseErr, http.StatusUnauthorized, apperrors.CodeUnauthorized)

	// New session in the same family must now be revoked in DB AND evicted from Redis cache!
	if _, err := fx.svc.VerifySession(ctx, ref1.AccessToken); err == nil {
		t.Fatal("access token from compromised family must be revoked immediately")
	}
	if _, err := fx.svc.Refresh(ctx, RefreshInput{RefreshToken: ref1.RefreshToken}); err == nil {
		t.Fatal("refresh token from compromised family must be rejected")
	}

	logs := fx.logBuf.String()
	if !strings.Contains(logs, "auth.refresh_reuse_detected") {
		t.Fatalf("expected auth.refresh_reuse_detected alert in logs: %s", logs)
	}
	if strings.Contains(logs, reg.RefreshToken) || strings.Contains(logs, ref1.RefreshToken) || strings.Contains(logs, ref1.AccessToken) {
		t.Fatalf("security alert log leaked raw token: %s", logs)
	}
}

func TestService_Refresh_ExpiredTokenReturns401(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	reg, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "expire@daymark.app",
		Password:   "expire-password-123",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	fx.clk.Advance(720*time.Hour + time.Second)
	_, err = fx.svc.Refresh(ctx, RefreshInput{RefreshToken: reg.RefreshToken})
	assertAppError(t, err, http.StatusUnauthorized, apperrors.CodeUnauthorized)
}

func TestService_RevokeSession_CrossUserDeniedAndSessionStaysActive(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	userA, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "usera@daymark.app",
		Password:   "password-user-a",
		ClientType: ClientTypeWeb,
	})
	if err != nil {
		t.Fatalf("Register A failed: %v", err)
	}
	userB, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "userb@daymark.app",
		Password:   "password-user-b",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Register B failed: %v", err)
	}

	// IDOR attempt: User A tries to revoke User B's session.
	err = fx.svc.RevokeSession(ctx, userA.User.ID, userB.SessionID)
	assertAppError(t, err, http.StatusNotFound, apperrors.CodeNotFound)

	// User B's session must remain active and verifiable.
	verified, err := fx.svc.VerifySession(ctx, userB.AccessToken)
	if err != nil {
		t.Fatalf("User B session must stay active after failed IDOR attempt: %v", err)
	}
	if verified.UserID != userB.User.ID || verified.SessionID != userB.SessionID {
		t.Fatalf("unexpected verified session: %+v", verified)
	}
}

func TestService_VerifySession_CacheAsideLogoutAndLogoutAll(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	s1, err := fx.svc.Register(ctx, RegisterInput{
		Email:      "sessions@daymark.app",
		Password:   "sessions-pass-123",
		ClientType: ClientTypeWeb,
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	s2, err := fx.svc.Login(ctx, LoginInput{
		Email:      "sessions@daymark.app",
		Password:   "sessions-pass-123",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Login #2 failed: %v", err)
	}

	// VerifySession serves cache hit without hitting repo.
	beforeDBCalls := fx.repo.getSessionAccessCnt.Load()
	v1, err := fx.svc.VerifySession(ctx, s1.AccessToken)
	if err != nil {
		t.Fatalf("VerifySession(cached) failed: %v", err)
	}
	if v1.SessionID != s1.SessionID || fx.repo.getSessionAccessCnt.Load() != beforeDBCalls {
		t.Fatalf("expected cache-aside hit with 0 DB calls, got delta=%d", fx.repo.getSessionAccessCnt.Load()-beforeDBCalls)
	}

	// Cache failure gracefully falls back to PostgreSQL.
	fx.cache.forceErr = errors.New("redis connection refused")
	v1Fallback, err := fx.svc.VerifySession(ctx, s1.AccessToken)
	if err != nil {
		t.Fatalf("VerifySession fallback failed: %v", err)
	}
	if v1Fallback.SessionID != s1.SessionID {
		t.Fatalf("unexpected fallback session: %+v", v1Fallback)
	}
	fx.cache.forceErr = nil

	// ListActiveSessions marks is_current accurately.
	list, err := fx.svc.ListActiveSessions(ctx, s1.User.ID, s1.SessionID)
	if err != nil {
		t.Fatalf("ListActiveSessions failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 active sessions, got %d", len(list))
	}
	currentFound := 0
	for _, item := range list {
		if item.IsCurrent {
			currentFound++
			if item.ID != s1.SessionID {
				t.Fatalf("wrong session marked current: %s", item.ID)
			}
		}
	}
	if currentFound != 1 {
		t.Fatalf("expected exactly 1 current session, got %d", currentFound)
	}

	// Logout revokes s1 and evicts cache; s2 stays active.
	if err := fx.svc.Logout(ctx, s1.User.ID, s1.SessionID); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if _, err := fx.svc.VerifySession(ctx, s1.AccessToken); err == nil {
		t.Fatal("logged-out session must fail VerifySession")
	}
	if _, err := fx.svc.VerifySession(ctx, s2.AccessToken); err != nil {
		t.Fatalf("other active session s2 should still verify: %v", err)
	}

	// LogoutAll revokes all remaining sessions and evicts cache.
	if err := fx.svc.LogoutAll(ctx, s1.User.ID); err != nil {
		t.Fatalf("LogoutAll failed: %v", err)
	}
	if _, err := fx.svc.VerifySession(ctx, s2.AccessToken); err == nil {
		t.Fatal("LogoutAll must invalidate s2 immediately")
	}

	// Expired session fails VerifySession even if present in cache.
	s3, err := fx.svc.Login(ctx, LoginInput{
		Email:      "sessions@daymark.app",
		Password:   "sessions-pass-123",
		ClientType: ClientTypeMobile,
	})
	if err != nil {
		t.Fatalf("Login #3 failed: %v", err)
	}
	fx.clk.Advance(15*time.Minute + time.Second)
	if _, err := fx.svc.VerifySession(ctx, s3.AccessToken); err == nil {
		t.Fatal("expired access token must fail VerifySession")
	}
}

func TestService_Login_EmptyOrOversizedEmailSkipsDBAndRunsDummyHash(t *testing.T) {
	ctx := context.Background()
	fx := newTestAuthService(t, fastTestArgon2Params())

	var derivations atomic.Int64
	realDerive := fx.hasher.deriveKey
	fx.hasher.deriveKey = func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
		derivations.Add(1)
		return realDerive(password, salt, iterations, memory, threads, keyLen)
	}

	for _, badEmail := range []string{"   ", strings.Repeat("a", 300) + "@daymark.app"} {
		beforeDB := fx.repo.getUserByEmailCnt.Load()
		beforeDeriv := derivations.Load()

		_, err := fx.svc.Login(ctx, LoginInput{
			Email:      badEmail,
			Password:   "any-password-123",
			ClientType: ClientTypeMobile,
		})
		appErr := assertAppError(t, err, http.StatusUnauthorized, apperrors.CodeUnauthorized)
		if appErr.Message != InvalidCredentialsMessage {
			t.Fatalf("unexpected error message: %q", appErr.Message)
		}
		if fx.repo.getUserByEmailCnt.Load() != beforeDB {
			t.Fatalf("empty/oversized email must not hit DB")
		}
		if derivations.Load() != beforeDeriv+1 {
			t.Fatalf("empty/oversized email must still run dummy Argon2id derivation")
		}
	}
}

func TestAuthResult_LogValueMasksBothPointerAndValue(t *testing.T) {
	res := &AuthResult{
		ClientType:   ClientTypeMobile,
		AccessToken:  "raw-access-token-secret",
		RefreshToken: "raw-refresh-token-secret",
		CSRFToken:    "raw-csrf-token-secret",
	}

	var buf bytes.Buffer
	log := logger.NewWithWriter(&buf, "info", "test")
	log.Info("auth_res_ptr", "result", res)
	log.Info("auth_res_val", "result", *res)

	out := buf.String()
	for _, secret := range []string{"raw-access-token-secret", "raw-refresh-token-secret", "raw-csrf-token-secret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("AuthResult.LogValue leaked %q in log output: %s", secret, out)
		}
	}
}
