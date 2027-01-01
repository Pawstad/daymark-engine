package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

const OpaqueTokenBytes = 32

// GenerateOpaqueToken creates a 256-bit cryptographically random URL-safe token
// alongside its lowercase SHA-256 hex digest for storage in PostgreSQL and Redis.
func GenerateOpaqueToken() (raw string, hash string, err error) {
	buf := make([]byte, OpaqueTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate opaque token: %w", err)
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, HashToken(raw), nil
}

// HashToken returns the deterministic lowercase SHA-256 hex digest of a raw token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
