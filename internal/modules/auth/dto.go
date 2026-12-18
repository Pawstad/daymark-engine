package auth

import (
	"time"

	"github.com/google/uuid"
)

type RegisterRequest struct {
	Email       string     `json:"email"`
	Password    string     `json:"password"`
	DisplayName string     `json:"display_name"`
	Timezone    string     `json:"timezone"`
	ClientType  ClientType `json:"client_type"`
}

type LoginRequest struct {
	Email      string     `json:"email"`
	Password   string     `json:"password"`
	ClientType ClientType `json:"client_type"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type AuthUserSummary struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	EmailVerified bool      `json:"email_verified"`
}

// AuthResponse intentionally omits access_token/refresh_token for Web clients
// and omits csrf_token for Mobile clients.
type AuthResponse struct {
	User         AuthUserSummary `json:"user"`
	SessionID    uuid.UUID       `json:"session_id"`
	ClientType   ClientType      `json:"client_type"`
	AccessToken  string          `json:"access_token,omitempty"`
	RefreshToken string          `json:"refresh_token,omitempty"`
	CSRFToken    string          `json:"csrf_token,omitempty"`
	ExpiresIn    int64           `json:"expires_in"`
}

// SessionItemResponse exposes safe active-session metadata without token hashes.
type SessionItemResponse struct {
	ID         uuid.UUID  `json:"id"`
	ClientType ClientType `json:"client_type"`
	UserAgent  string     `json:"user_agent"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	IsCurrent  bool       `json:"is_current"`
}
