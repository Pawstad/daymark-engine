package user

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
	"github.com/Pawstad/daymark-engine/internal/shared/validation"
)

const maxDisplayNameLength = 100

type Service struct {
	repo UserRepository
	clk  clock.Clock
}

func NewService(repo UserRepository, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &Service{repo: repo, clk: clk}
}

func (s *Service) GetProfile(ctx context.Context, userID uuid.UUID) (*Profile, error) {
	p, err := s.repo.GetProfileByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			return nil, apperrors.NotFound("user profile not found")
		}
		return nil, apperrors.Internal(err)
	}
	return p, nil
}

func (s *Service) UpdateProfile(ctx context.Context, userID uuid.UUID, in UpdateProfileInput) (*Profile, error) {
	displayName, err := validation.NormalizeDisplayName(in.DisplayName, maxDisplayNameLength, true)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Timezone) == "" {
		return nil, validation.FieldError("timezone", "is required")
	}
	tz, err := validation.NormalizeTimezone(in.Timezone, "")
	if err != nil {
		return nil, err
	}

	p, err := s.repo.UpdateProfile(ctx, userID, displayName, tz, s.clk.Now().UTC())
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			return nil, apperrors.NotFound("user profile not found")
		}
		return nil, apperrors.Internal(err)
	}
	return p, nil
}
