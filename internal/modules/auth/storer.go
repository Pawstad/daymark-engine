package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aarondl/authboss/v3"
	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
)

// storerBackend is the narrow repository contract needed by Authboss ServerStorer.
type storerBackend interface {
	GetUserByEmail(ctx context.Context, email string) (*AuthbossUser, error)
	CreateUserWithProfile(ctx context.Context, params CreateUserWithProfileParams) (*AuthbossUser, error)
	UpdateUserAuthState(ctx context.Context, user *AuthbossUser, updatedAt time.Time) (*AuthbossUser, error)
}

// ServerStorer implements authboss.CreatingServerStorer backed by PostgresRepository.
type ServerStorer struct {
	repo storerBackend
	clk  clock.Clock
}

var _ authboss.CreatingServerStorer = (*ServerStorer)(nil)

func NewServerStorer(repo storerBackend, clk clock.Clock) *ServerStorer {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &ServerStorer{
		repo: repo,
		clk:  clk,
	}
}

// New allocates a blank, unconfirmed AuthbossUser ready to be populated before Create.
func (s *ServerStorer) New(_ context.Context) authboss.User {
	return &AuthbossUser{
		ID:        uuid.New(),
		Confirmed: false,
	}
}

// Load looks up a user by normalized email (PID) and returns bare authboss.ErrUserNotFound on miss.
func (s *ServerStorer) Load(ctx context.Context, key string) (authboss.User, error) {
	email := NormalizeEmail(key)
	if email == "" {
		return nil, authboss.ErrUserNotFound
	}

	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, authboss.ErrUserNotFound
		}
		return nil, fmt.Errorf("load authboss user: %w", err)
	}
	return user, nil
}

// Create persists a new unconfirmed user together with its companion user_profiles row
// and returns bare authboss.ErrUserFound on duplicate email (Authboss v3 checks with ==).
func (s *ServerStorer) Create(ctx context.Context, user authboss.User) error {
	u, ok := user.(*AuthbossUser)
	if !ok || u == nil {
		return fmt.Errorf("create authboss user: unexpected user type %T", user)
	}

	if u.ID == uuid.Nil {
		u.ID = uuid.New()
	}
	u.Email = NormalizeEmail(u.Email)
	// MVP invariant: registration must never auto-verify email.
	u.Confirmed = false

	createdAt := u.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.clk.Now().UTC()
	}

	created, err := s.repo.CreateUserWithProfile(ctx, CreateUserWithProfileParams{
		UserID:       u.ID,
		Email:        u.Email,
		PasswordHash: u.PasswordHash,
		Timezone:     defaultUserTimezone,
		CreatedAt:    createdAt,
	})
	if err != nil {
		if errors.Is(err, ErrEmailAlreadyExists) {
			return authboss.ErrUserFound
		}
		return fmt.Errorf("create authboss user: %w", err)
	}

	*u = *created
	return nil
}

// Save updates an existing user's Authboss auth state and returns bare authboss.ErrUserNotFound on miss.
func (s *ServerStorer) Save(ctx context.Context, user authboss.User) error {
	u, ok := user.(*AuthbossUser)
	if !ok || u == nil {
		return fmt.Errorf("save authboss user: unexpected user type %T", user)
	}

	updated, err := s.repo.UpdateUserAuthState(ctx, u, s.clk.Now().UTC())
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return authboss.ErrUserNotFound
		}
		return fmt.Errorf("save authboss user: %w", err)
	}

	*u = *updated
	return nil
}
