package user

import (
	"time"

	"github.com/google/uuid"
)

type Profile struct {
	UserID        uuid.UUID
	Email         string
	EmailVerified bool
	DisplayName   string
	Timezone      string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type UpdateProfileInput struct {
	DisplayName string
	Timezone    string
}
