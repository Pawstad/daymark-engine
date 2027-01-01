package user

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Pawstad/daymark-engine/internal/platform/database/sqlc"
)

type stubUserQuerier struct {
	sqlc.Querier
	getRow    sqlc.GetUserProfileByUserIDRow
	getErr    error
	updateRow sqlc.UpdateUserProfileRow
	updateErr error
	gotUpdate sqlc.UpdateUserProfileParams
}

func (s *stubUserQuerier) GetUserProfileByUserID(_ context.Context, _ uuid.UUID) (sqlc.GetUserProfileByUserIDRow, error) {
	return s.getRow, s.getErr
}

func (s *stubUserQuerier) UpdateUserProfile(_ context.Context, arg sqlc.UpdateUserProfileParams) (sqlc.UpdateUserProfileRow, error) {
	s.gotUpdate = arg
	return s.updateRow, s.updateErr
}

func TestPostgresRepository_GetProfileByUserID(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	jakarta := time.FixedZone("WIB", 7*3600)
	created := time.Date(2026, 12, 18, 12, 0, 0, 0, jakarta)

	t.Run("maps row to UTC Profile", func(t *testing.T) {
		repo := &PostgresRepository{queries: &stubUserQuerier{
			getRow: sqlc.GetUserProfileByUserIDRow{
				UserID:      userID,
				Email:       "alice@daymark.app",
				Confirmed:   true,
				DisplayName: "Alice",
				Timezone:    "Asia/Jakarta",
				CreatedAt:   pgtype.Timestamptz{Time: created, Valid: true},
				UpdatedAt:   pgtype.Timestamptz{Time: created, Valid: true},
			},
		}}

		p, err := repo.GetProfileByUserID(ctx, userID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.UserID != userID || p.Email != "alice@daymark.app" || !p.EmailVerified ||
			p.DisplayName != "Alice" || p.Timezone != "Asia/Jakarta" ||
			p.CreatedAt.Location() != time.UTC || !p.CreatedAt.Equal(created.UTC()) {
			t.Fatalf("unexpected profile: %+v", p)
		}
	})

	t.Run("maps pgx.ErrNoRows to ErrProfileNotFound", func(t *testing.T) {
		repo := &PostgresRepository{queries: &stubUserQuerier{getErr: pgx.ErrNoRows}}
		if _, err := repo.GetProfileByUserID(ctx, userID); !errors.Is(err, ErrProfileNotFound) {
			t.Fatalf("expected ErrProfileNotFound, got %v", err)
		}
	})

	t.Run("wraps unexpected database errors", func(t *testing.T) {
		dbErr := errors.New("connection reset")
		repo := &PostgresRepository{queries: &stubUserQuerier{getErr: dbErr}}
		if _, err := repo.GetProfileByUserID(ctx, userID); !errors.Is(err, dbErr) {
			t.Fatalf("expected wrapped dbErr, got %v", err)
		}
	})
}

func TestPostgresRepository_UpdateProfile(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	now := time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC)

	t.Run("passes DisplayName, Timezone, and UTC UpdatedAt to sqlc", func(t *testing.T) {
		q := &stubUserQuerier{
			updateRow: sqlc.UpdateUserProfileRow{
				UserID:      userID,
				Email:       "alice@daymark.app",
				Confirmed:   false,
				DisplayName: "Alice Updated",
				Timezone:    "Asia/Jakarta",
				CreatedAt:   pgtype.Timestamptz{Time: now, Valid: true},
				UpdatedAt:   pgtype.Timestamptz{Time: now, Valid: true},
			},
		}
		repo := &PostgresRepository{queries: q}

		p, err := repo.UpdateProfile(ctx, userID, "Alice Updated", "Asia/Jakarta", now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if q.gotUpdate.UserID != userID || q.gotUpdate.DisplayName != "Alice Updated" ||
			q.gotUpdate.Timezone != "Asia/Jakarta" || !q.gotUpdate.UpdatedAt.Time.Equal(now) {
			t.Fatalf("unexpected UpdateUserProfileParams: %+v", q.gotUpdate)
		}
		if p.DisplayName != "Alice Updated" || p.Timezone != "Asia/Jakarta" || p.EmailVerified {
			t.Fatalf("unexpected updated profile: %+v", p)
		}
	})

	t.Run("fills zero updatedAt with current UTC time", func(t *testing.T) {
		q := &stubUserQuerier{
			updateRow: sqlc.UpdateUserProfileRow{UserID: userID},
		}
		repo := &PostgresRepository{queries: q}
		if _, err := repo.UpdateProfile(ctx, userID, "Alice", "UTC", time.Time{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !q.gotUpdate.UpdatedAt.Valid || q.gotUpdate.UpdatedAt.Time.IsZero() {
			t.Fatalf("expected non-zero UpdatedAt fallback, got %+v", q.gotUpdate.UpdatedAt)
		}
	})

	t.Run("maps pgx.ErrNoRows to ErrProfileNotFound", func(t *testing.T) {
		repo := &PostgresRepository{queries: &stubUserQuerier{updateErr: pgx.ErrNoRows}}
		if _, err := repo.UpdateProfile(ctx, userID, "Alice", "UTC", now); !errors.Is(err, ErrProfileNotFound) {
			t.Fatalf("expected ErrProfileNotFound, got %v", err)
		}
	})

	t.Run("wraps unexpected database errors", func(t *testing.T) {
		dbErr := errors.New("deadlock detected")
		repo := &PostgresRepository{queries: &stubUserQuerier{updateErr: dbErr}}
		if _, err := repo.UpdateProfile(ctx, userID, "Alice", "UTC", now); !errors.Is(err, dbErr) {
			t.Fatalf("expected wrapped dbErr, got %v", err)
		}
	})
}
