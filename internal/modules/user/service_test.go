package user

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

type fakeUserRepo struct {
	profiles map[uuid.UUID]*Profile
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{profiles: make(map[uuid.UUID]*Profile)}
}

func (r *fakeUserRepo) GetProfileByUserID(_ context.Context, userID uuid.UUID) (*Profile, error) {
	p, ok := r.profiles[userID]
	if !ok {
		return nil, ErrProfileNotFound
	}
	cp := *p
	return &cp, nil
}

func (r *fakeUserRepo) UpdateProfile(_ context.Context, userID uuid.UUID, displayName, timezone string, updatedAt time.Time) (*Profile, error) {
	p, ok := r.profiles[userID]
	if !ok {
		return nil, ErrProfileNotFound
	}
	p.DisplayName = displayName
	p.Timezone = timezone
	p.UpdatedAt = updatedAt.UTC()
	cp := *p
	return &cp, nil
}

func TestService_GetProfile_ReturnsSafeProfileAnd404OnMissing(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	repo := newFakeUserRepo()
	userID := uuid.New()
	repo.profiles[userID] = &Profile{
		UserID:        userID,
		Email:         "alice@daymark.app",
		EmailVerified: false,
		DisplayName:   "Alice",
		Timezone:      "UTC",
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	svc := NewService(repo, clock.NewFixed(now))

	got, err := svc.GetProfile(ctx, userID)
	if err != nil {
		t.Fatalf("GetProfile failed: %v", err)
	}
	if got.UserID != userID || got.Email != "alice@daymark.app" || got.EmailVerified || got.DisplayName != "Alice" || got.Timezone != "UTC" {
		t.Fatalf("unexpected profile: %+v", got)
	}

	_, missingErr := svc.GetProfile(ctx, uuid.New())
	appErr, ok := apperrors.AsAppError(missingErr)
	if !ok || appErr.HTTPStatus != http.StatusNotFound || appErr.Code != apperrors.CodeNotFound {
		t.Fatalf("expected 404 NOT_FOUND, got %v", missingErr)
	}
}

func TestService_UpdateProfile_ValidatesDisplayNameAndIANATimezone(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(now)
	repo := newFakeUserRepo()
	userID := uuid.New()
	repo.profiles[userID] = &Profile{
		UserID:        userID,
		Email:         "alice@daymark.app",
		EmailVerified: false,
		DisplayName:   "Old Name",
		Timezone:      "UTC",
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	svc := NewService(repo, clk)
	clk.Advance(time.Minute)

	updated, err := svc.UpdateProfile(ctx, userID, UpdateProfileInput{
		DisplayName: "  Alice Wijaya  ",
		Timezone:    " Asia/Jakarta ",
	})
	if err != nil {
		t.Fatalf("UpdateProfile valid input failed: %v", err)
	}
	if updated.DisplayName != "Alice Wijaya" || updated.Timezone != "Asia/Jakarta" || updated.EmailVerified {
		t.Fatalf("unexpected updated profile: %+v", updated)
	}
	if !updated.UpdatedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("expected UpdatedAt=%v, got %v", now.Add(time.Minute), updated.UpdatedAt)
	}

	for _, tc := range []struct {
		name  string
		in    UpdateProfileInput
		field string
	}{
		{"blank display_name", UpdateProfileInput{DisplayName: "   ", Timezone: "UTC"}, "display_name"},
		{"oversized display_name", UpdateProfileInput{DisplayName: strings.Repeat("a", 101), Timezone: "UTC"}, "display_name"},
		{"invalid timezone", UpdateProfileInput{DisplayName: "Alice", Timezone: "Mars/Olympus"}, "timezone"},
		{"blank timezone", UpdateProfileInput{DisplayName: "Alice", Timezone: "   "}, "timezone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.UpdateProfile(ctx, userID, tc.in)
			appErr, ok := apperrors.AsAppError(err)
			if !ok || appErr.HTTPStatus != http.StatusBadRequest || appErr.Code != apperrors.CodeValidation || appErr.Details[tc.field] == "" {
				t.Fatalf("expected 400 VALIDATION_ERROR on %q, got %v", tc.field, err)
			}
		})
	}

	// Updating a non-existent profile returns 404 NOT_FOUND.
	_, missingErr := svc.UpdateProfile(ctx, uuid.New(), UpdateProfileInput{DisplayName: "Ghost", Timezone: "UTC"})
	appErr, ok := apperrors.AsAppError(missingErr)
	if !ok || appErr.HTTPStatus != http.StatusNotFound || appErr.Code != apperrors.CodeNotFound {
		t.Fatalf("expected 404 NOT_FOUND on missing profile update, got %v", missingErr)
	}
}
