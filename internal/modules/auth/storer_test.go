package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aarondl/authboss/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	"github.com/Pawstad/daymark-engine/internal/platform/database/sqlc"
	"github.com/Pawstad/daymark-engine/internal/platform/logger"
)

// Compile-time assertions required by Task 3 acceptance criteria.
var (
	_ authboss.AuthableUser         = (*AuthbossUser)(nil)
	_ authboss.LockableUser         = (*AuthbossUser)(nil)
	_ authboss.ConfirmableUser      = (*AuthbossUser)(nil)
	_ authboss.RecoverableUser      = (*AuthbossUser)(nil)
	_ authboss.CreatingServerStorer = (*ServerStorer)(nil)
	_ AuthRepository                = (*PostgresRepository)(nil)
)

// shortcut: in-memory sqlc.Querier stub for fast unit tests without Docker Postgres;
// real SQL constraints, indexes, and transaction rollbacks are verified against PG 17 in Task 8.
type stubSQLCQuerier struct {
	usersByEmail     map[string]sqlc.User
	usersByID        map[uuid.UUID]sqlc.User
	profilesByUserID map[uuid.UUID]sqlc.UserProfile
	sessionsByID     map[uuid.UUID]sqlc.AuthSession

	forceCreateProfileErr   error
	accessHashQueryCalls    int
	refreshHashQueryCalls   int
	lastRevokedAt           pgtype.Timestamptz
	lastRotatedAt           pgtype.Timestamptz
	lastUpdatedAt           pgtype.Timestamptz
	lastFailedLoginNow      pgtype.Timestamptz
	lastCreateUserCreatedAt pgtype.Timestamptz
}

func newStubSQLCQuerier() *stubSQLCQuerier {
	return &stubSQLCQuerier{
		usersByEmail:     make(map[string]sqlc.User),
		usersByID:        make(map[uuid.UUID]sqlc.User),
		profilesByUserID: make(map[uuid.UUID]sqlc.UserProfile),
		sessionsByID:     make(map[uuid.UUID]sqlc.AuthSession),
	}
}

func (q *stubSQLCQuerier) CreateUser(_ context.Context, arg sqlc.CreateUserParams) (sqlc.User, error) {
	q.lastCreateUserCreatedAt = arg.CreatedAt
	if !arg.CreatedAt.Valid {
		return sqlc.User{}, &pgconn.PgError{Code: "23502", ColumnName: "created_at"}
	}
	email := strings.ToLower(arg.Email)
	if _, exists := q.usersByEmail[email]; exists {
		return sqlc.User{}, &pgconn.PgError{Code: "23505", ConstraintName: "users_email_key"}
	}
	u := sqlc.User{
		ID:           arg.ID,
		Email:        email,
		PasswordHash: arg.PasswordHash,
		Confirmed:    false,
		CreatedAt:    arg.CreatedAt,
		UpdatedAt:    arg.CreatedAt,
	}
	q.usersByEmail[email] = u
	q.usersByID[u.ID] = u
	return u, nil
}

func (q *stubSQLCQuerier) CreateUserProfile(_ context.Context, arg sqlc.CreateUserProfileParams) (sqlc.UserProfile, error) {
	if q.forceCreateProfileErr != nil {
		return sqlc.UserProfile{}, q.forceCreateProfileErr
	}
	if !arg.CreatedAt.Valid {
		return sqlc.UserProfile{}, &pgconn.PgError{Code: "23502", ColumnName: "created_at"}
	}
	p := sqlc.UserProfile{
		UserID:      arg.UserID,
		DisplayName: arg.DisplayName,
		Timezone:    arg.Timezone,
		CreatedAt:   arg.CreatedAt,
		UpdatedAt:   arg.CreatedAt,
	}
	q.profilesByUserID[arg.UserID] = p
	return p, nil
}

func (q *stubSQLCQuerier) GetUserByEmail(_ context.Context, email string) (sqlc.User, error) {
	u, ok := q.usersByEmail[strings.ToLower(email)]
	if !ok {
		return sqlc.User{}, pgx.ErrNoRows
	}
	return u, nil
}

func (q *stubSQLCQuerier) GetUserByID(_ context.Context, id uuid.UUID) (sqlc.User, error) {
	u, ok := q.usersByID[id]
	if !ok {
		return sqlc.User{}, pgx.ErrNoRows
	}
	return u, nil
}

func (q *stubSQLCQuerier) UpdateUserAuthState(_ context.Context, arg sqlc.UpdateUserAuthStateParams) (sqlc.User, error) {
	q.lastUpdatedAt = arg.UpdatedAt
	if !arg.UpdatedAt.Valid {
		return sqlc.User{}, &pgconn.PgError{Code: "23502", ColumnName: "updated_at"}
	}
	u, ok := q.usersByID[arg.ID]
	if !ok {
		return sqlc.User{}, pgx.ErrNoRows
	}
	u.PasswordHash = arg.PasswordHash
	u.Confirmed = arg.Confirmed
	u.ConfirmSelector = arg.ConfirmSelector
	u.ConfirmVerifier = arg.ConfirmVerifier
	u.RecoverSelector = arg.RecoverSelector
	u.RecoverVerifier = arg.RecoverVerifier
	u.RecoverExpiry = arg.RecoverExpiry
	u.AttemptCount = arg.AttemptCount
	u.LastAttempt = arg.LastAttempt
	u.LockedUntil = arg.LockedUntil
	u.UpdatedAt = arg.UpdatedAt
	q.usersByID[u.ID] = u
	q.usersByEmail[u.Email] = u
	return u, nil
}

func (q *stubSQLCQuerier) UpdateUserPasswordHash(_ context.Context, arg sqlc.UpdateUserPasswordHashParams) error {
	q.lastUpdatedAt = arg.UpdatedAt
	if !arg.UpdatedAt.Valid {
		return &pgconn.PgError{Code: "23502", ColumnName: "updated_at"}
	}
	// Matches real pgx :exec behavior: 0 updated rows returns nil, not pgx.ErrNoRows.
	u, ok := q.usersByID[arg.ID]
	if !ok {
		return nil
	}
	u.PasswordHash = arg.PasswordHash
	u.UpdatedAt = arg.UpdatedAt
	q.usersByID[u.ID] = u
	q.usersByEmail[u.Email] = u
	return nil
}

func (q *stubSQLCQuerier) RecordFailedLoginAttempt(_ context.Context, arg sqlc.RecordFailedLoginAttemptParams) (sqlc.RecordFailedLoginAttemptRow, error) {
	q.lastFailedLoginNow = arg.Now
	if !arg.Now.Valid {
		return sqlc.RecordFailedLoginAttemptRow{}, &pgconn.PgError{Code: "23502", ColumnName: "updated_at"}
	}
	u, ok := q.usersByID[arg.ID]
	if !ok {
		return sqlc.RecordFailedLoginAttemptRow{}, pgx.ErrNoRows
	}
	now := arg.Now.Time.UTC()
	if u.LockedUntil.Valid && !u.LockedUntil.Time.After(now) {
		u.AttemptCount = 1
	} else {
		u.AttemptCount++
	}
	u.LastAttempt = arg.Now
	if u.LockedUntil.Valid && u.LockedUntil.Time.After(now) {
		// Keep active lock.
	} else if u.AttemptCount >= arg.MaxAttempts {
		u.LockedUntil = arg.LockUntil
	} else {
		u.LockedUntil = pgtype.Timestamptz{}
	}
	u.UpdatedAt = arg.Now
	q.usersByID[u.ID] = u
	q.usersByEmail[u.Email] = u
	return sqlc.RecordFailedLoginAttemptRow{
		ID:           u.ID,
		AttemptCount: u.AttemptCount,
		LastAttempt:  u.LastAttempt,
		LockedUntil:  u.LockedUntil,
	}, nil
}

func (q *stubSQLCQuerier) ResetLoginAttempts(_ context.Context, arg sqlc.ResetLoginAttemptsParams) error {
	q.lastUpdatedAt = arg.UpdatedAt
	if !arg.UpdatedAt.Valid {
		return &pgconn.PgError{Code: "23502", ColumnName: "updated_at"}
	}
	u, ok := q.usersByID[arg.ID]
	if !ok {
		return nil
	}
	u.AttemptCount = 0
	u.LockedUntil = pgtype.Timestamptz{}
	u.UpdatedAt = arg.UpdatedAt
	q.usersByID[u.ID] = u
	q.usersByEmail[u.Email] = u
	return nil
}

func (q *stubSQLCQuerier) CreateSession(_ context.Context, arg sqlc.CreateSessionParams) (sqlc.AuthSession, error) {
	if !arg.ExpiresAt.Valid {
		return sqlc.AuthSession{}, &pgconn.PgError{Code: "23502", ColumnName: "expires_at"}
	}
	if !arg.CreatedAt.Valid {
		return sqlc.AuthSession{}, &pgconn.PgError{Code: "23502", ColumnName: "created_at"}
	}
	if _, exists := q.sessionsByID[arg.ID]; exists {
		return sqlc.AuthSession{}, &pgconn.PgError{Code: "23505", ConstraintName: "auth_sessions_pkey"}
	}
	s := sqlc.AuthSession{
		ID:               arg.ID,
		UserID:           arg.UserID,
		FamilyID:         arg.FamilyID,
		ClientType:       arg.ClientType,
		AccessTokenHash:  arg.AccessTokenHash,
		RefreshTokenHash: arg.RefreshTokenHash,
		UserAgent:        arg.UserAgent,
		IpAddress:        arg.IpAddress,
		ExpiresAt:        arg.ExpiresAt,
		RefreshExpiresAt: arg.RefreshExpiresAt,
		CreatedAt:        arg.CreatedAt,
	}
	q.sessionsByID[s.ID] = s
	return s, nil
}

func (q *stubSQLCQuerier) GetSessionByAccessHash(_ context.Context, accessTokenHash string) (sqlc.AuthSession, error) {
	q.accessHashQueryCalls++
	for _, s := range q.sessionsByID {
		if s.AccessTokenHash == accessTokenHash {
			return s, nil
		}
	}
	return sqlc.AuthSession{}, pgx.ErrNoRows
}

func (q *stubSQLCQuerier) GetSessionByRefreshHash(_ context.Context, refreshTokenHash pgtype.Text) (sqlc.AuthSession, error) {
	q.refreshHashQueryCalls++
	if !refreshTokenHash.Valid {
		return sqlc.AuthSession{}, pgx.ErrNoRows
	}
	for _, s := range q.sessionsByID {
		if s.RefreshTokenHash.Valid && s.RefreshTokenHash.String == refreshTokenHash.String {
			return s, nil
		}
	}
	return sqlc.AuthSession{}, pgx.ErrNoRows
}

func (q *stubSQLCQuerier) MarkSessionRotated(_ context.Context, arg sqlc.MarkSessionRotatedParams) (int64, error) {
	q.lastRotatedAt = arg.RotatedAt
	s, ok := q.sessionsByID[arg.ID]
	if !ok || s.RotatedAt.Valid || s.RevokedAt.Valid {
		return 0, nil
	}
	s.RotatedAt = arg.RotatedAt
	q.sessionsByID[s.ID] = s
	return 1, nil
}

func (q *stubSQLCQuerier) RevokeSessionByIDAndUser(_ context.Context, arg sqlc.RevokeSessionByIDAndUserParams) (sqlc.RevokeSessionByIDAndUserRow, error) {
	q.lastRevokedAt = arg.RevokedAt
	s, ok := q.sessionsByID[arg.ID]
	if !ok || s.UserID != arg.UserID || s.RevokedAt.Valid {
		return sqlc.RevokeSessionByIDAndUserRow{}, pgx.ErrNoRows
	}
	s.RevokedAt = arg.RevokedAt
	q.sessionsByID[s.ID] = s
	return sqlc.RevokeSessionByIDAndUserRow{ID: s.ID, AccessTokenHash: s.AccessTokenHash}, nil
}

func (q *stubSQLCQuerier) RevokeSessionFamily(_ context.Context, arg sqlc.RevokeSessionFamilyParams) ([]string, error) {
	q.lastRevokedAt = arg.RevokedAt
	hashes := []string{}
	for id, s := range q.sessionsByID {
		if s.FamilyID == arg.FamilyID && !s.RevokedAt.Valid {
			s.RevokedAt = arg.RevokedAt
			q.sessionsByID[id] = s
			hashes = append(hashes, s.AccessTokenHash)
		}
	}
	return hashes, nil
}

func (q *stubSQLCQuerier) RevokeAllUserSessions(_ context.Context, arg sqlc.RevokeAllUserSessionsParams) ([]string, error) {
	q.lastRevokedAt = arg.RevokedAt
	hashes := []string{}
	for id, s := range q.sessionsByID {
		if s.UserID == arg.UserID && !s.RevokedAt.Valid && !s.RotatedAt.Valid {
			s.RevokedAt = arg.RevokedAt
			q.sessionsByID[id] = s
			hashes = append(hashes, s.AccessTokenHash)
		}
	}
	return hashes, nil
}

func (q *stubSQLCQuerier) DeleteExpiredSessions(_ context.Context, arg sqlc.DeleteExpiredSessionsParams) (int64, error) {
	var deleted int64
	for id, s := range q.sessionsByID {
		expiredMobile := s.RefreshExpiresAt.Valid && !s.RefreshExpiresAt.Time.After(arg.Now.Time)
		expiredWeb := !s.RefreshExpiresAt.Valid && !s.ExpiresAt.Time.After(arg.Now.Time)
		oldRevoked := s.RevokedAt.Valid && !s.RevokedAt.Time.After(arg.RevokedBefore.Time)
		if expiredMobile || expiredWeb || oldRevoked {
			delete(q.sessionsByID, id)
			deleted++
		}
	}
	return deleted, nil
}

func (q *stubSQLCQuerier) ListActiveSessionsByUser(_ context.Context, arg sqlc.ListActiveSessionsByUserParams) ([]sqlc.ListActiveSessionsByUserRow, error) {
	out := []sqlc.ListActiveSessionsByUserRow{}
	for _, s := range q.sessionsByID {
		if s.UserID == arg.UserID && !s.RevokedAt.Valid && !s.RotatedAt.Valid && s.ExpiresAt.Time.After(arg.ExpiresAt.Time) {
			out = append(out, sqlc.ListActiveSessionsByUserRow{
				ID:         s.ID,
				UserID:     s.UserID,
				FamilyID:   s.FamilyID,
				ClientType: s.ClientType,
				UserAgent:  s.UserAgent,
				IpAddress:  s.IpAddress,
				ExpiresAt:  s.ExpiresAt,
				CreatedAt:  s.CreatedAt,
			})
		}
	}
	return out, nil
}

func (q *stubSQLCQuerier) GetUserProfileByUserID(_ context.Context, _ uuid.UUID) (sqlc.GetUserProfileByUserIDRow, error) {
	return sqlc.GetUserProfileByUserIDRow{}, pgx.ErrNoRows
}

func (q *stubSQLCQuerier) UpdateUserProfile(_ context.Context, _ sqlc.UpdateUserProfileParams) (sqlc.UpdateUserProfileRow, error) {
	return sqlc.UpdateUserProfileRow{}, pgx.ErrNoRows
}

func (q *stubSQLCQuerier) PingDB(_ context.Context) (int32, error) {
	return 1, nil
}

func newTestPostgresRepo(q *stubSQLCQuerier) (*PostgresRepository, *int) {
	txCalls := 0
	repo := &PostgresRepository{
		queries: q,
		runInTx: func(_ context.Context, fn func(sqlc.Querier) error) error {
			txCalls++
			// Snapshot maps so failed tx rolls back like PostgreSQL.
			usersByEmailSnap := make(map[string]sqlc.User, len(q.usersByEmail))
			for k, v := range q.usersByEmail {
				usersByEmailSnap[k] = v
			}
			usersByIDSnap := make(map[uuid.UUID]sqlc.User, len(q.usersByID))
			for k, v := range q.usersByID {
				usersByIDSnap[k] = v
			}
			profilesSnap := make(map[uuid.UUID]sqlc.UserProfile, len(q.profilesByUserID))
			for k, v := range q.profilesByUserID {
				profilesSnap[k] = v
			}
			sessionsSnap := make(map[uuid.UUID]sqlc.AuthSession, len(q.sessionsByID))
			for k, v := range q.sessionsByID {
				sessionsSnap[k] = v
			}
			if err := fn(q); err != nil {
				q.usersByEmail = usersByEmailSnap
				q.usersByID = usersByIDSnap
				q.profilesByUserID = profilesSnap
				q.sessionsByID = sessionsSnap
				return err
			}
			return nil
		},
	}
	return repo, &txCalls
}

func TestModel_EmailClientTypeAndSessionStateHelpers(t *testing.T) {
	// ParseClientType & IsValid.
	for _, tc := range []struct {
		raw  string
		want ClientType
		ok   bool
	}{
		{"web", ClientTypeWeb, true},
		{"  MOBILE ", ClientTypeMobile, true},
		{"desktop", "", false},
		{"", "", false},
	} {
		got, err := ParseClientType(tc.raw)
		if tc.ok && (err != nil || got != tc.want || !got.IsValid()) {
			t.Fatalf("ParseClientType(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
		if !tc.ok && !errors.Is(err, ErrInvalidClientType) {
			t.Fatalf("ParseClientType(%q) err = %v, want ErrInvalidClientType", tc.raw, err)
		}
	}

	// ValidateEmail rejects malformed, display-name, oversized, and IP-literal addresses.
	if err := ValidateEmail("alice.smith+1@daymark.app"); err != nil {
		t.Fatalf("expected valid email, got %v", err)
	}
	for _, bad := range []string{
		"",
		strings.Repeat("a", 250) + "@b.com",
		"not-an-email",
		"Alice <alice@daymark.app>",
		"alice@[127.0.0.1]",
		"alice@127.0.0.1",
		"alice@localhost",
		"alice @daymark.app",
	} {
		if err := ValidateEmail(bad); !errors.Is(err, ErrInvalidEmail) {
			t.Fatalf("ValidateEmail(%q) err = %v, want ErrInvalidEmail", bad, err)
		}
	}

	// Session state boundary checks.
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	s := &Session{
		ExpiresAt:        now.Add(15 * time.Minute),
		RefreshExpiresAt: now.Add(24 * time.Hour),
	}
	if s.IsRevoked() || s.IsRotated() {
		t.Fatal("fresh session must not be revoked or rotated")
	}
	if s.IsExpired(now) || !s.IsExpired(now.Add(15*time.Minute)) || !s.IsExpired(now.Add(16*time.Minute)) {
		t.Fatal("IsExpired boundary mismatch (exact ExpiresAt must count as expired)")
	}
	if s.IsRefreshExpired(now) || !s.IsRefreshExpired(now.Add(24*time.Hour)) {
		t.Fatal("IsRefreshExpired boundary mismatch")
	}
	s.RefreshExpiresAt = time.Time{}
	if !s.IsRefreshExpired(now) {
		t.Fatal("zero RefreshExpiresAt must count as refresh-expired")
	}
	s.RotatedAt = now
	s.RevokedAt = now
	if !s.IsRotated() || !s.IsRevoked() {
		t.Fatal("expected IsRotated and IsRevoked to report true when timestamps are set")
	}
}

func TestAuthbossUser_InterfacesNormalizationAndRedaction(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	u := &AuthbossUser{ID: uuid.New()}

	u.PutPID("  Alice.Example@Daymark.App  ")
	if got := u.GetPID(); got != "alice.example@daymark.app" {
		t.Fatalf("GetPID() = %q, want normalized lowercase email", got)
	}
	if got := u.GetEmail(); got != "alice.example@daymark.app" {
		t.Fatalf("GetEmail() = %q, want normalized lowercase email", got)
	}

	u.PutEmail("  BOB@DAYMARK.APP ")
	if got := u.GetPID(); got != "bob@daymark.app" {
		t.Fatalf("PutEmail must keep PID normalized: got %q", got)
	}

	u.PutPassword("$argon2id$v=19$m=19456,t=2,p=1$salt$hash")
	if u.GetPassword() != "$argon2id$v=19$m=19456,t=2,p=1$salt$hash" {
		t.Fatalf("unexpected GetPassword() = %q", u.GetPassword())
	}

	u.PutConfirmed(false)
	u.PutConfirmSelector("confirm-sel")
	u.PutConfirmVerifier("confirm-ver-secret")
	u.PutRecoverSelector("recover-sel")
	u.PutRecoverVerifier("recover-ver-secret")
	u.PutRecoverExpiry(now.Add(time.Hour))
	u.PutAttemptCount(-3)
	if u.GetAttemptCount() != 0 {
		t.Fatalf("negative attempt count should clamp to 0, got %d", u.GetAttemptCount())
	}
	u.PutAttemptCount(5)
	u.PutLastAttempt(now)
	u.PutLocked(now.Add(15 * time.Minute))

	if u.GetConfirmed() {
		t.Fatal("expected Confirmed=false")
	}
	if u.GetConfirmSelector() != "confirm-sel" || u.GetConfirmVerifier() != "confirm-ver-secret" {
		t.Fatal("confirmable getter/setter mismatch")
	}
	if u.GetRecoverSelector() != "recover-sel" || u.GetRecoverVerifier() != "recover-ver-secret" || !u.GetRecoverExpiry().Equal(now.Add(time.Hour)) {
		t.Fatal("recoverable getter/setter mismatch")
	}
	if u.GetAttemptCount() != 5 || !u.GetLastAttempt().Equal(now) || !u.GetLocked().Equal(now.Add(15*time.Minute)) {
		t.Fatal("lockable getter/setter mismatch")
	}
	if !u.IsLocked(now.Add(5 * time.Minute)) {
		t.Fatal("expected user to be locked before LockedUntil")
	}
	if u.IsLocked(now.Add(15 * time.Minute)) {
		t.Fatal("expected user not to be locked at or after LockedUntil")
	}

	var buf bytes.Buffer
	log := logger.NewWithWriter(&buf, "info", "test")
	// Verify LogValue masks secrets for BOTH pointer (*AuthbossUser) and value (AuthbossUser).
	log.Info("user_snapshot_ptr", "user", u)
	log.Info("user_snapshot_val", "user", *u)
	out := buf.String()
	for _, secret := range []string{"$argon2id$", "confirm-ver-secret", "recover-ver-secret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("AuthbossUser.LogValue leaked %q in log output: %s", secret, out)
		}
	}
}

func TestServerStorer_CreateLoadSaveAndStrictAuthbossErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	q := newStubSQLCQuerier()
	repo, _ := newTestPostgresRepo(q)
	storer := NewServerStorer(repo, clk)

	// Authboss v3 checks strict equality (err == authboss.ErrUserNotFound).
	if _, err := storer.Load(ctx, "missing@daymark.app"); err != authboss.ErrUserNotFound {
		t.Fatalf("Load(missing) err = %v, want exact authboss.ErrUserNotFound", err)
	}

	rawUser := storer.New(ctx)
	u, ok := rawUser.(*AuthbossUser)
	if !ok {
		t.Fatalf("New() returned %T, want *AuthbossUser", rawUser)
	}
	if u.ID == uuid.Nil || u.Confirmed {
		t.Fatalf("New() must initialize non-nil UUID and Confirmed=false: id=%s confirmed=%v", u.ID, u.Confirmed)
	}

	// Create normalizes email, preserves Confirmed=false, AND creates a companion user_profiles row.
	u.PutEmail("  User@Daymark.App  ")
	u.PutPassword("$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g")
	u.PutConfirmed(true)

	if err := storer.Create(ctx, u); err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if u.Confirmed || u.Email != "user@daymark.app" {
		t.Fatalf("Create invariant broken: email=%q confirmed=%v", u.Email, u.Confirmed)
	}
	if prof, exists := q.profilesByUserID[u.ID]; !exists || prof.Timezone != "UTC" {
		t.Fatalf("ServerStorer.Create must also create user_profiles row, got exists=%v prof=%+v", exists, prof)
	}

	// Authboss v3 register checks `case err == authboss.ErrUserFound:` with strict ==.
	dup := storer.New(ctx).(*AuthbossUser)
	dup.PutEmail("USER@daymark.app")
	dup.PutPassword(u.PasswordHash)
	if err := storer.Create(ctx, dup); err != authboss.ErrUserFound {
		t.Fatalf("duplicate Create err = %v, want exact authboss.ErrUserFound (for Authboss == check)", err)
	}

	loadedRaw, err := storer.Load(ctx, "  USER@DAYMARK.APP ")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	loaded := loadedRaw.(*AuthbossUser)
	if loaded.ID != u.ID || loaded.Confirmed {
		t.Fatalf("loaded user mismatch: got id=%s confirmed=%v", loaded.ID, loaded.Confirmed)
	}

	clk.Advance(time.Minute)
	loaded.PutConfirmSelector("sel-1")
	loaded.PutConfirmVerifier("ver-1")
	if err := storer.Save(ctx, loaded); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	reloaded, err := storer.Load(ctx, loaded.Email)
	if err != nil {
		t.Fatalf("Load after Save failed: %v", err)
	}
	if reloaded.(*AuthbossUser).GetConfirmSelector() != "sel-1" {
		t.Fatal("Save did not persist ConfirmSelector")
	}

	ghost := &AuthbossUser{ID: uuid.New(), Email: "ghost@daymark.app"}
	if err := storer.Save(ctx, ghost); err != authboss.ErrUserNotFound {
		t.Fatalf("Save(missing) err = %v, want exact authboss.ErrUserNotFound", err)
	}
}

func TestPostgresRepository_UserProfileLockoutAndErrorMappings(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	q := newStubSQLCQuerier()
	repo, txCalls := newTestPostgresRepo(q)

	// Zero CreatedAt and nil UserID are safely defaulted so Postgres NOT NULL never fails.
	created, err := repo.CreateUserWithProfile(ctx, CreateUserWithProfileParams{
		Email:        "  Alice@Daymark.App ",
		PasswordHash: "phc-hash",
		DisplayName:  "Alice",
	})
	if err != nil {
		t.Fatalf("CreateUserWithProfile failed: %v", err)
	}
	if *txCalls != 1 || created.ID == uuid.Nil || !q.lastCreateUserCreatedAt.Valid {
		t.Fatalf("expected transactional create with non-nil UUID and valid CreatedAt")
	}
	if created.Email != "alice@daymark.app" || created.Confirmed {
		t.Fatalf("unexpected created user: email=%q confirmed=%v", created.Email, created.Confirmed)
	}
	if prof, ok := q.profilesByUserID[created.ID]; !ok || prof.DisplayName != "Alice" || prof.Timezone != "UTC" {
		t.Fatalf("unexpected created profile: %+v", prof)
	}

	// Profile creation failure rolls back the users row.
	q.forceCreateProfileErr = errors.New("profile insert failed")
	if _, err := repo.CreateUserWithProfile(ctx, CreateUserWithProfileParams{
		Email:        "rollback@daymark.app",
		PasswordHash: "phc-hash",
		CreatedAt:    now,
	}); err == nil {
		t.Fatal("expected error when CreateUserProfile fails")
	}
	q.forceCreateProfileErr = nil
	if _, err := repo.GetUserByEmail(ctx, "rollback@daymark.app"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("failed profile insert must roll back user row, got err=%v", err)
	}

	// Duplicate email maps 23505 -> ErrEmailAlreadyExists.
	_, err = repo.CreateUserWithProfile(ctx, CreateUserWithProfileParams{
		UserID:       uuid.New(),
		Email:        "ALICE@DAYMARK.APP",
		PasswordHash: "phc-hash",
		CreatedAt:    now,
	})
	if !errors.Is(err, ErrEmailAlreadyExists) {
		t.Fatalf("duplicate CreateUserWithProfile err = %v, want ErrEmailAlreadyExists", err)
	}

	// GetUserByEmail & GetUserByID hits and misses.
	if got, err := repo.GetUserByEmail(ctx, " ALICE@daymark.app "); err != nil || got.ID != created.ID {
		t.Fatalf("GetUserByEmail failed: got=%+v err=%v", got, err)
	}
	if _, err := repo.GetUserByID(ctx, uuid.New()); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("GetUserByID(missing) err = %v, want ErrUserNotFound", err)
	}

	// UpdatePasswordHash persists hash and guards zero UpdatedAt.
	if err := repo.UpdatePasswordHash(ctx, created.ID, "new-phc-hash", time.Time{}); err != nil {
		t.Fatalf("UpdatePasswordHash failed: %v", err)
	}
	if !q.lastUpdatedAt.Valid {
		t.Fatal("UpdatePasswordHash must never pass NULL updated_at")
	}
	uHash, _ := repo.GetUserByID(ctx, created.ID)
	if uHash.PasswordHash != "new-phc-hash" {
		t.Fatalf("PasswordHash not updated: got %q", uHash.PasswordHash)
	}

	// Atomic lockout progression, invalid policy guards, missing user, expired-lock reset, and zero-timestamp safety.
	if _, err := repo.RecordFailedLoginAttempt(ctx, created.ID, now, 0, now.Add(15*time.Minute)); !errors.Is(err, ErrInvalidLockoutPolicy) {
		t.Fatalf("RecordFailedLoginAttempt(maxAttempts=0) err = %v, want ErrInvalidLockoutPolicy", err)
	}
	if _, err := repo.RecordFailedLoginAttempt(ctx, created.ID, now, 5, time.Time{}); !errors.Is(err, ErrInvalidLockoutPolicy) {
		t.Fatalf("RecordFailedLoginAttempt(zero lockUntil) err = %v, want ErrInvalidLockoutPolicy", err)
	}
	if _, err := repo.RecordFailedLoginAttempt(ctx, uuid.New(), now, 5, now.Add(15*time.Minute)); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("RecordFailedLoginAttempt(missing) err = %v, want ErrUserNotFound", err)
	}
	for i := 1; i <= 5; i++ {
		state, err := repo.RecordFailedLoginAttempt(ctx, created.ID, now, 5, now.Add(15*time.Minute))
		if err != nil {
			t.Fatalf("RecordFailedLoginAttempt #%d failed: %v", i, err)
		}
		if state.AttemptCount != i {
			t.Fatalf("attempt %d: got count=%d", i, state.AttemptCount)
		}
		if i == 5 && !state.LockedUntil.Equal(now.Add(15*time.Minute)) {
			t.Fatalf("attempt 5 should lock until %v, got %v", now.Add(15*time.Minute), state.LockedUntil)
		}
	}
	// After lock expires, next failure resets count to 1.
	afterLock := now.Add(16 * time.Minute)
	stateAfterExpiry, err := repo.RecordFailedLoginAttempt(ctx, created.ID, afterLock, 5, afterLock.Add(15*time.Minute))
	if err != nil || stateAfterExpiry.AttemptCount != 1 || !stateAfterExpiry.LockedUntil.IsZero() {
		t.Fatalf("expected attempt_count reset to 1 after expired lock, got %+v err=%v", stateAfterExpiry, err)
	}

	// ResetLoginAttempts guards zero UpdatedAt.
	if err := repo.ResetLoginAttempts(ctx, created.ID, time.Time{}); err != nil {
		t.Fatalf("ResetLoginAttempts failed: %v", err)
	}
	if !q.lastUpdatedAt.Valid {
		t.Fatal("ResetLoginAttempts must never pass NULL updated_at")
	}
	uAfterReset, _ := repo.GetUserByID(ctx, created.ID)
	if uAfterReset.AttemptCount != 0 || !uAfterReset.LockedUntil.IsZero() {
		t.Fatalf("expected reset login attempts, got count=%d locked=%v", uAfterReset.AttemptCount, uAfterReset.LockedUntil)
	}
}

func TestPostgresRepository_SessionsRotationRevocationAndTimestampGuards(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	q := newStubSQLCQuerier()
	repo, _ := newTestPostgresRepo(q)
	userID := uuid.New()

	// Empty access & refresh hashes short-circuit without hitting the DB.
	if _, err := repo.GetSessionByAccessHash(ctx, ""); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("GetSessionByAccessHash(empty) err = %v, want ErrSessionNotFound", err)
	}
	if q.accessHashQueryCalls != 0 {
		t.Fatalf("expected 0 DB calls for empty access hash, got %d", q.accessHashQueryCalls)
	}
	if _, err := repo.GetSessionByRefreshHash(ctx, ""); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("GetSessionByRefreshHash(empty) err = %v, want ErrSessionNotFound", err)
	}
	if q.refreshHashQueryCalls != 0 {
		t.Fatalf("expected 0 DB calls for empty refresh hash, got %d", q.refreshHashQueryCalls)
	}

	// Oversized UserAgent and IPAddress are capped cleanly on UTF-8 boundaries.
	longUA := strings.Repeat("é", 400) // 800 bytes of 2-byte UTF-8 runes
	longIP := strings.Repeat("1", 100)
	sCapped, err := repo.CreateSession(ctx, CreateSessionParams{
		UserID:          userID,
		ClientType:      ClientTypeWeb,
		AccessTokenHash: "access-hash-capped",
		UserAgent:       longUA,
		IPAddress:       longIP,
		ExpiresAt:       now.Add(time.Hour),
		CreatedAt:       now,
	})
	if err != nil {
		t.Fatalf("CreateSession(capped) failed: %v", err)
	}
	if len(sCapped.UserAgent) > maxSessionUserAgentBytes || len(sCapped.IPAddress) > maxSessionIPAddressBytes || !utf8.ValidString(sCapped.UserAgent) {
		t.Fatalf("expected valid UTF-8 UserAgent<=%d and IPAddress<=%d bytes, got %d and %d",
			maxSessionUserAgentBytes, maxSessionIPAddressBytes, len(sCapped.UserAgent), len(sCapped.IPAddress))
	}
	// Revoke helper session so subsequent assertions start clean.
	_, _ = repo.RevokeSessionByIDAndUser(ctx, sCapped.ID, userID, now)

	// Zero ExpiresAt is rejected before touching DB.
	if _, err := repo.CreateSession(ctx, CreateSessionParams{
		UserID:          userID,
		ClientType:      ClientTypeMobile,
		AccessTokenHash: "missing-exp",
	}); !errors.Is(err, ErrInvalidSessionExpiry) {
		t.Fatalf("CreateSession(zero ExpiresAt) err = %v, want ErrInvalidSessionExpiry", err)
	}

	// Nil ID / FamilyID and zero CreatedAt are defaulted safely.
	s1, err := repo.CreateSession(ctx, CreateSessionParams{
		UserID:           userID,
		ClientType:       ClientTypeMobile,
		AccessTokenHash:  "access-hash-1",
		RefreshTokenHash: "refresh-hash-1",
		UserAgent:        "Daymark-iOS",
		IPAddress:        "127.0.0.1",
		ExpiresAt:        now.Add(15 * time.Minute),
		RefreshExpiresAt: now.Add(720 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateSession #1 failed: %v", err)
	}
	if s1.ID == uuid.Nil || s1.FamilyID == uuid.Nil || s1.CreatedAt.IsZero() {
		t.Fatalf("CreateSession must default nil ID/FamilyID and zero CreatedAt: %+v", s1)
	}

	// Lookup by access & refresh hash (hits and misses).
	if got, err := repo.GetSessionByAccessHash(ctx, "access-hash-1"); err != nil || got.ID != s1.ID {
		t.Fatalf("GetSessionByAccessHash failed: got=%+v err=%v", got, err)
	}
	if _, err := repo.GetSessionByAccessHash(ctx, "no-such-access"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("GetSessionByAccessHash(missing) err = %v, want ErrSessionNotFound", err)
	}
	if got, err := repo.GetSessionByRefreshHash(ctx, "refresh-hash-1"); err != nil || got.ID != s1.ID {
		t.Fatalf("GetSessionByRefreshHash failed: got=%+v err=%v", got, err)
	}
	if _, err := repo.GetSessionByRefreshHash(ctx, "no-such-refresh"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("GetSessionByRefreshHash(missing) err = %v, want ErrSessionNotFound", err)
	}

	// RotateSession guards zero RotatedAt (never writes NULL) and creates s2 in same family.
	s2, err := repo.RotateSession(ctx, RotateSessionParams{
		OldSessionID: s1.ID,
		RotatedAt:    time.Time{}, // zero must be defaulted, never SQL NULL
		NewSession: CreateSessionParams{
			UserID:           userID,
			FamilyID:         s1.FamilyID,
			ClientType:       ClientTypeMobile,
			AccessTokenHash:  "access-hash-2",
			RefreshTokenHash: "refresh-hash-2",
			UserAgent:        "Daymark-iOS",
			IPAddress:        "127.0.0.1",
			ExpiresAt:        now.Add(16 * time.Minute),
			RefreshExpiresAt: now.Add(720 * time.Hour),
			CreatedAt:        now.Add(time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("RotateSession failed: %v", err)
	}
	if !q.lastRotatedAt.Valid {
		t.Fatal("RotateSession must never pass NULL rotated_at")
	}

	// ListActiveSessionsByUser excludes rotated s1 even while s1.ExpiresAt > now!
	active, err := repo.ListActiveSessionsByUser(ctx, userID, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("ListActiveSessionsByUser failed: %v", err)
	}
	if len(active) != 1 || active[0].ID != s2.ID {
		t.Fatalf("expected only active unrotated session s2, got %+v", active)
	}

	// Second RotateSession on already-rotated s1 returns ErrSessionAlreadyRotated.
	_, err = repo.RotateSession(ctx, RotateSessionParams{
		OldSessionID: s1.ID,
		RotatedAt:    now.Add(2 * time.Minute),
		NewSession: CreateSessionParams{
			UserID:           userID,
			FamilyID:         s1.FamilyID,
			ClientType:       ClientTypeMobile,
			AccessTokenHash:  "access-hash-3",
			RefreshTokenHash: "refresh-hash-3",
			ExpiresAt:        now.Add(17 * time.Minute),
			RefreshExpiresAt: now.Add(720 * time.Hour),
			CreatedAt:        now.Add(2 * time.Minute),
		},
	})
	if !errors.Is(err, ErrSessionAlreadyRotated) {
		t.Fatalf("second RotateSession err = %v, want ErrSessionAlreadyRotated", err)
	}

	// Create a second independent web session so we can test RevokeSessionFamily vs RevokeAllUserSessions.
	sWeb, err := repo.CreateSession(ctx, CreateSessionParams{
		UserID:          userID,
		ClientType:      ClientTypeWeb,
		AccessTokenHash: "access-hash-web",
		ExpiresAt:       now.Add(24 * time.Hour),
		CreatedAt:       now,
	})
	if err != nil {
		t.Fatalf("CreateSession(web) failed: %v", err)
	}

	// RevokeSessionFamily with zero revokedAt must still write non-NULL revoked_at and return revoked hashes.
	famHashes, err := repo.RevokeSessionFamily(ctx, s1.FamilyID, time.Time{})
	if err != nil {
		t.Fatalf("RevokeSessionFamily failed: %v", err)
	}
	if !q.lastRevokedAt.Valid {
		t.Fatal("RevokeSessionFamily must never pass NULL revoked_at")
	}
	if len(famHashes) != 2 {
		t.Fatalf("expected 2 sessions in family revoked, got %v", famHashes)
	}

	// Cross-user revoke fails with ErrSessionNotFound.
	if _, err := repo.RevokeSessionByIDAndUser(ctx, sWeb.ID, uuid.New(), now.Add(3*time.Minute)); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("cross-user RevokeSessionByIDAndUser err = %v, want ErrSessionNotFound", err)
	}

	// Owner revoke with zero revokedAt still writes non-NULL revoked_at.
	revokedHash, err := repo.RevokeSessionByIDAndUser(ctx, sWeb.ID, userID, time.Time{})
	if err != nil {
		t.Fatalf("owner RevokeSessionByIDAndUser failed: %v", err)
	}
	if !q.lastRevokedAt.Valid || revokedHash != "access-hash-web" {
		t.Fatalf("unexpected revoke result: valid=%v hash=%q", q.lastRevokedAt.Valid, revokedHash)
	}

	// RevokeAllUserSessions revokes only unrotated active sessions (skips dead rotated rows).
	sRotOld, _ := repo.CreateSession(ctx, CreateSessionParams{
		UserID:           userID,
		ClientType:       ClientTypeMobile,
		AccessTokenHash:  "access-hash-rot-old",
		RefreshTokenHash: "refresh-hash-rot-old",
		ExpiresAt:        now.Add(15 * time.Minute),
		RefreshExpiresAt: now.Add(720 * time.Hour),
		CreatedAt:        now,
	})
	sRotCur, _ := repo.RotateSession(ctx, RotateSessionParams{
		OldSessionID: sRotOld.ID,
		RotatedAt:    now.Add(time.Minute),
		NewSession: CreateSessionParams{
			UserID:           userID,
			FamilyID:         sRotOld.FamilyID,
			ClientType:       ClientTypeMobile,
			AccessTokenHash:  "access-hash-rot-cur",
			RefreshTokenHash: "refresh-hash-rot-cur",
			ExpiresAt:        now.Add(16 * time.Minute),
			RefreshExpiresAt: now.Add(720 * time.Hour),
			CreatedAt:        now.Add(time.Minute),
		},
	})
	allHashes, err := repo.RevokeAllUserSessions(ctx, userID, time.Time{})
	if err != nil {
		t.Fatalf("RevokeAllUserSessions failed: %v", err)
	}
	if !q.lastRevokedAt.Valid || len(allHashes) != 1 || allHashes[0] != sRotCur.AccessTokenHash {
		t.Fatalf("RevokeAllUserSessions must revoke only unrotated active session %q, got valid=%v hashes=%v",
			sRotCur.AccessTokenHash, q.lastRevokedAt.Valid, allHashes)
	}

	// DeleteExpiredSessions purges expired web/mobile and old revoked rows while preserving
	// active sessions and rotated mobile sessions still inside their refresh window (reuse detection).
	activeWeb, _ := repo.CreateSession(ctx, CreateSessionParams{
		UserID:          userID,
		ClientType:      ClientTypeWeb,
		AccessTokenHash: "access-keep-active-web",
		ExpiresAt:       now.Add(48 * time.Hour),
		CreatedAt:       now,
	})
	expiredWeb, _ := repo.CreateSession(ctx, CreateSessionParams{
		UserID:          userID,
		ClientType:      ClientTypeWeb,
		AccessTokenHash: "access-del-expired-web",
		ExpiresAt:       now.Add(time.Minute),
		CreatedAt:       now,
	})
	deletedCount, err := repo.DeleteExpiredSessions(ctx, now.Add(2*time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("DeleteExpiredSessions failed: %v", err)
	}
	if deletedCount == 0 {
		t.Fatal("expected DeleteExpiredSessions to delete expired/old-revoked rows")
	}
	if _, err := repo.GetSessionByAccessHash(ctx, expiredWeb.AccessTokenHash); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expired web session should be deleted, got err=%v", err)
	}
	if _, err := repo.GetSessionByAccessHash(ctx, activeWeb.AccessTokenHash); err != nil {
		t.Fatalf("active web session must be kept, got err=%v", err)
	}
	if _, err := repo.GetSessionByAccessHash(ctx, sRotOld.AccessTokenHash); err != nil {
		t.Fatalf("rotated mobile session inside refresh window must be kept for reuse detection, got err=%v", err)
	}
}
