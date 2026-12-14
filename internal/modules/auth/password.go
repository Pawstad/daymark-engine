package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aarondl/authboss/v3"
	"golang.org/x/crypto/argon2"

	"github.com/Pawstad/daymark-engine/config"
)

const (
	MinPasswordBytes = 8
	MaxPasswordBytes = 72

	// Safety bounds when decoding stored PHC strings so corrupted or crafted hashes
	// cannot trigger memory/CPU exhaustion during verification.
	maxDecodedMemoryKiB   = 512 * 1024 // 512 MiB
	maxDecodedIterations  = 20
	maxDecodedParallelism = 16
	minDecodedSaltLength  = 8
	maxDecodedSaltLength  = 64
	minDecodedKeyLength   = 16
	maxDecodedKeyLength   = 128

	dummyComparePassword = "daymark-dummy-password-for-timing-equalization"
)

var (
	ErrPasswordTooShort   = errors.New("password must be at least 8 bytes")
	ErrPasswordTooLong    = errors.New("password must not exceed 72 bytes")
	ErrPasswordMismatch   = errors.New("password does not match hash")
	ErrInvalidHashFormat  = errors.New("invalid argon2id hash format")
	ErrHasherBusy         = errors.New("password hasher concurrency limit reached")
	ErrInvalidHasherParam = errors.New("invalid argon2id hasher parameter")
)

// ValidatePasswordPolicy enforces the finalized MVP 8-72 byte password bounds.
func ValidatePasswordPolicy(raw string) error {
	switch {
	case len(raw) < MinPasswordBytes:
		return ErrPasswordTooShort
	case len(raw) > MaxPasswordBytes:
		return ErrPasswordTooLong
	default:
		return nil
	}
}

// Argon2Params configures parameterized Argon2id hashing and bounded concurrency.
type Argon2Params struct {
	MemoryKiB      uint32
	Iterations     uint32
	Parallelism    uint8
	SaltLength     uint32
	KeyLength      uint32
	MaxConcurrency int
	AcquireTimeout time.Duration
}

// DefaultArgon2Params returns the OWASP baseline Argon2id configuration.
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		MemoryKiB:      19456, // 19 MiB
		Iterations:     2,
		Parallelism:    1,
		SaltLength:     16,
		KeyLength:      32,
		MaxConcurrency: 4,
		AcquireTimeout: 2 * time.Second,
	}
}

// Argon2ParamsFromConfig maps validated AuthConfig settings into Argon2Params.
func Argon2ParamsFromConfig(cfg config.AuthConfig) Argon2Params {
	return Argon2Params{
		MemoryKiB:      cfg.Argon2MemoryKiB,
		Iterations:     cfg.Argon2Iterations,
		Parallelism:    cfg.Argon2Parallelism,
		SaltLength:     cfg.Argon2SaltLength,
		KeyLength:      cfg.Argon2KeyLength,
		MaxConcurrency: cfg.HashMaxConcurrency,
		AcquireTimeout: cfg.HashAcquireTimeout,
	}
}

func (p Argon2Params) Validate() error {
	if p.MemoryKiB < 1024 || p.MemoryKiB > maxDecodedMemoryKiB {
		return fmt.Errorf("%w: memoryKiB=%d out of range", ErrInvalidHasherParam, p.MemoryKiB)
	}
	if p.Iterations < 1 || p.Iterations > maxDecodedIterations {
		return fmt.Errorf("%w: iterations=%d out of range", ErrInvalidHasherParam, p.Iterations)
	}
	if p.Parallelism < 1 || p.Parallelism > maxDecodedParallelism {
		return fmt.Errorf("%w: parallelism=%d out of range", ErrInvalidHasherParam, p.Parallelism)
	}
	if p.SaltLength < 16 || p.SaltLength > maxDecodedSaltLength {
		return fmt.Errorf("%w: saltLength=%d out of range", ErrInvalidHasherParam, p.SaltLength)
	}
	if p.KeyLength < 16 || p.KeyLength > maxDecodedKeyLength {
		return fmt.Errorf("%w: keyLength=%d out of range", ErrInvalidHasherParam, p.KeyLength)
	}
	if p.MaxConcurrency < 1 {
		return fmt.Errorf("%w: maxConcurrency=%d must be >= 1", ErrInvalidHasherParam, p.MaxConcurrency)
	}
	if p.AcquireTimeout <= 0 {
		return fmt.Errorf("%w: acquireTimeout=%s must be > 0", ErrInvalidHasherParam, p.AcquireTimeout)
	}
	return nil
}

// Argon2Hasher implements authboss.Hasher using parameterized Argon2id in PHC string format,
// protected by a bounded concurrency semaphore and context-aware APIs.
type Argon2Hasher struct {
	params    Argon2Params
	sem       chan struct{}
	dummyHash string
	deriveKey func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte
}

var _ authboss.Hasher = (*Argon2Hasher)(nil)

func NewArgon2Hasher(params Argon2Params) (*Argon2Hasher, error) {
	if err := params.Validate(); err != nil {
		return nil, err
	}

	h := &Argon2Hasher{
		params:    params,
		sem:       make(chan struct{}, params.MaxConcurrency),
		deriveKey: argon2.IDKey,
	}

	// Pre-generate a valid PHC dummy hash with current params for constant-work unknown-user timing.
	dummySalt := make([]byte, params.SaltLength)
	if _, err := rand.Read(dummySalt); err != nil {
		return nil, fmt.Errorf("init dummy salt: %w", err)
	}
	dummyDerived := h.deriveKey(
		[]byte("daymark-precomputed-dummy-secret"),
		dummySalt,
		params.Iterations,
		params.MemoryKiB,
		params.Parallelism,
		params.KeyLength,
	)
	h.dummyHash = formatPHCHash(params.MemoryKiB, params.Iterations, params.Parallelism, dummySalt, dummyDerived)

	return h, nil
}

// GenerateHash satisfies authboss.Hasher. Bounded by AcquireTimeout.
func (h *Argon2Hasher) GenerateHash(password string) (string, error) {
	return h.HashContext(context.Background(), password)
}

// CompareHashAndPassword satisfies authboss.Hasher. Bounded by AcquireTimeout.
func (h *Argon2Hasher) CompareHashAndPassword(encodedHash, password string) error {
	return h.CompareContext(context.Background(), encodedHash, password)
}

// HashContext validates password policy, acquires a hashing slot, and returns a PHC-encoded Argon2id hash.
func (h *Argon2Hasher) HashContext(ctx context.Context, password string) (string, error) {
	if err := ValidatePasswordPolicy(password); err != nil {
		return "", err
	}
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()

	salt := make([]byte, h.params.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate argon2id salt: %w", err)
	}

	derived := h.deriveKey(
		[]byte(password),
		salt,
		h.params.Iterations,
		h.params.MemoryKiB,
		h.params.Parallelism,
		h.params.KeyLength,
	)

	return formatPHCHash(h.params.MemoryKiB, h.params.Iterations, h.params.Parallelism, salt, derived), nil
}

// CompareContext parses the stored PHC hash (supporting older parameters), acquires a hashing slot,
// and performs a constant-time Argon2id comparison.
func (h *Argon2Hasher) CompareContext(ctx context.Context, encodedHash, password string) error {
	parsed, err := parsePHCHash(encodedHash)
	if err != nil {
		return err
	}
	if len(password) > MaxPasswordBytes {
		return ErrPasswordMismatch
	}
	if err := h.acquire(ctx); err != nil {
		return err
	}
	defer h.release()

	derived := h.deriveKey(
		[]byte(password),
		parsed.salt,
		parsed.iterations,
		parsed.memoryKiB,
		parsed.parallelism,
		uint32(len(parsed.hash)),
	)

	if subtle.ConstantTimeCompare(derived, parsed.hash) != 1 {
		return ErrPasswordMismatch
	}
	return nil
}

// DummyCompare runs a full Argon2id derivation against a pre-encoded dummy hash to equalize
// login timing for non-existent emails. Returns nil on normal mismatch; returns ctx/semaphore errors.
func (h *Argon2Hasher) DummyCompare(ctx context.Context) error {
	err := h.CompareContext(ctx, h.dummyHash, dummyComparePassword)
	if errors.Is(err, ErrPasswordMismatch) {
		return nil
	}
	return err
}

// NeedsRehash reports whether an encoded PHC hash was produced with parameters
// that differ from the hasher's current configured Argon2Params.
func (h *Argon2Hasher) NeedsRehash(encodedHash string) (bool, error) {
	parsed, err := parsePHCHash(encodedHash)
	if err != nil {
		return false, err
	}
	matches := parsed.memoryKiB == h.params.MemoryKiB &&
		parsed.iterations == h.params.Iterations &&
		parsed.parallelism == h.params.Parallelism &&
		uint32(len(parsed.salt)) == h.params.SaltLength &&
		uint32(len(parsed.hash)) == h.params.KeyLength
	return !matches, nil
}

func (h *Argon2Hasher) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case h.sem <- struct{}{}:
		return nil
	default:
	}

	timer := time.NewTimer(h.params.AcquireTimeout)
	defer timer.Stop()

	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrHasherBusy
	}
}

func (h *Argon2Hasher) release() {
	<-h.sem
}

type parsedPHCHash struct {
	memoryKiB   uint32
	iterations  uint32
	parallelism uint8
	salt        []byte
	hash        []byte
}

func formatPHCHash(memoryKiB, iterations uint32, parallelism uint8, salt, hash []byte) string {
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		memoryKiB,
		iterations,
		parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	)
}

func parsePHCHash(encoded string) (parsedPHCHash, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}

	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}

	paramParts := strings.Split(parts[3], ",")
	if len(paramParts) != 3 {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}

	memVal, ok := parseUintParam(paramParts[0], "m=")
	if !ok || memVal < 1 || memVal > maxDecodedMemoryKiB {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}
	iterVal, ok := parseUintParam(paramParts[1], "t=")
	if !ok || iterVal < 1 || iterVal > maxDecodedIterations {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}
	parVal, ok := parseUintParam(paramParts[2], "p=")
	if !ok || parVal < 1 || parVal > maxDecodedParallelism {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < minDecodedSaltLength || len(salt) > maxDecodedSaltLength {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}

	hash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(hash) < minDecodedKeyLength || len(hash) > maxDecodedKeyLength {
		return parsedPHCHash{}, ErrInvalidHashFormat
	}

	return parsedPHCHash{
		memoryKiB:   uint32(memVal),
		iterations:  uint32(iterVal),
		parallelism: uint8(parVal),
		salt:        salt,
		hash:        hash,
	}, nil
}

func parseUintParam(part, prefix string) (uint64, bool) {
	raw, found := strings.CutPrefix(part, prefix)
	if !found || raw == "" {
		return 0, false
	}
	val, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return 0, false
	}
	return val, true
}
