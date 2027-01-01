package user

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pawstad/daymark-engine/internal/platform/database/sqlc"
)

type UserRepository interface {
	GetProfileByUserID(ctx context.Context, userID uuid.UUID) (*Profile, error)
	UpdateProfile(ctx context.Context, userID uuid.UUID, displayName, timezone string, updatedAt time.Time) (*Profile, error)
}

type PostgresRepository struct {
	queries sqlc.Querier
}

var _ UserRepository = (*PostgresRepository)(nil)

func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{queries: sqlc.New(pool)}
}

func (r *PostgresRepository) GetProfileByUserID(ctx context.Context, userID uuid.UUID) (*Profile, error) {
	row, err := r.queries.GetUserProfileByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProfileNotFound
		}
		return nil, fmt.Errorf("get user profile: %w", err)
	}
	return &Profile{
		UserID:        row.UserID,
		Email:         row.Email,
		EmailVerified: row.Confirmed,
		DisplayName:   row.DisplayName,
		Timezone:      row.Timezone,
		CreatedAt:     row.CreatedAt.Time.UTC(),
		UpdatedAt:     row.UpdatedAt.Time.UTC(),
	}, nil
}

func (r *PostgresRepository) UpdateProfile(
	ctx context.Context,
	userID uuid.UUID,
	displayName, timezone string,
	updatedAt time.Time,
) (*Profile, error) {
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	row, err := r.queries.UpdateUserProfile(ctx, sqlc.UpdateUserProfileParams{
		UserID:      userID,
		DisplayName: displayName,
		Timezone:    timezone,
		UpdatedAt:   pgtype.Timestamptz{Time: updatedAt.UTC(), Valid: true},
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProfileNotFound
		}
		return nil, fmt.Errorf("update user profile: %w", err)
	}
	return &Profile{
		UserID:        row.UserID,
		Email:         row.Email,
		EmailVerified: row.Confirmed,
		DisplayName:   row.DisplayName,
		Timezone:      row.Timezone,
		CreatedAt:     row.CreatedAt.Time.UTC(),
		UpdatedAt:     row.UpdatedAt.Time.UTC(),
	}, nil
}
