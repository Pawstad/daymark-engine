package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	csrfDomainPrefix = "daymark-csrf-v1"
	csrfNonceBytes   = 16
	minCSRFSecretLen = 32
)

// CSRFSigner issues and verifies session-bound HMAC-SHA256 CSRF tokens.
// Format: <base64url(16-byte nonce)>.<base64url(HMAC-SHA256)>
type CSRFSigner struct {
	secret []byte
}

func NewCSRFSigner(secret string) (*CSRFSigner, error) {
	if len(secret) < minCSRFSecretLen {
		return nil, fmt.Errorf("csrf secret must be at least %d bytes", minCSRFSecretLen)
	}
	key := make([]byte, len(secret))
	copy(key, secret)
	return &CSRFSigner{secret: key}, nil
}

func (s *CSRFSigner) Sign(sessionID uuid.UUID) (string, error) {
	if sessionID == uuid.Nil {
		return "", errors.New("session id must not be nil")
	}

	nonce := make([]byte, csrfNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate csrf nonce: %w", err)
	}

	mac := s.computeMAC(sessionID, nonce)
	return base64.RawURLEncoding.EncodeToString(nonce) + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func (s *CSRFSigner) Verify(sessionID uuid.UUID, token string) bool {
	if sessionID == uuid.Nil || token == "" {
		return false
	}

	noncePart, macPart, ok := strings.Cut(token, ".")
	if !ok ||
		len(noncePart) != base64.RawURLEncoding.EncodedLen(csrfNonceBytes) ||
		len(macPart) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return false
	}

	strict := base64.RawURLEncoding.Strict()
	nonce, err := strict.DecodeString(noncePart)
	if err != nil || len(nonce) != csrfNonceBytes {
		return false
	}

	providedMAC, err := strict.DecodeString(macPart)
	if err != nil || len(providedMAC) != sha256.Size {
		return false
	}

	expectedMAC := s.computeMAC(sessionID, nonce)
	return hmac.Equal(providedMAC, expectedMAC)
}

func (s *CSRFSigner) computeMAC(sessionID uuid.UUID, nonce []byte) []byte {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(csrfDomainPrefix))
	mac.Write([]byte(":"))
	mac.Write([]byte(sessionID.String()))
	mac.Write([]byte(":"))
	mac.Write(nonce)
	return mac.Sum(nil)
}
