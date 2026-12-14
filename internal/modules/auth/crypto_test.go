package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aarondl/authboss/v3"
	"github.com/caarlos0/env/v11"
	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"

	"github.com/Pawstad/daymark-engine/config"
)

const base64URLAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

func flipBase64URLChar(ch byte, mask int) byte {
	idx := strings.IndexByte(base64URLAlphabet, ch)
	if idx < 0 {
		panic("unexpected non-base64url char")
	}
	return base64URLAlphabet[idx^mask]
}

func defaultConfigArgon2Params(tb testing.TB) Argon2Params {
	tb.Helper()
	var authCfg config.AuthConfig
	if err := env.ParseWithOptions(&authCfg, env.Options{Environment: map[string]string{}}); err != nil {
		tb.Fatalf("parse default AuthConfig: %v", err)
	}
	return Argon2ParamsFromConfig(authCfg)
}

func fastTestArgon2Params() Argon2Params {
	return Argon2Params{
		MemoryKiB:      1024,
		Iterations:     1,
		Parallelism:    1,
		SaltLength:     16,
		KeyLength:      32,
		MaxConcurrency: 2,
		AcquireTimeout: 500 * time.Millisecond,
	}
}

func TestOpaqueToken_RandomUniqueAndDeterministicSHA256Hash(t *testing.T) {
	raw1, hash1, err := GenerateOpaqueToken()
	if err != nil {
		t.Fatalf("GenerateOpaqueToken #1 failed: %v", err)
	}
	raw2, hash2, err := GenerateOpaqueToken()
	if err != nil {
		t.Fatalf("GenerateOpaqueToken #2 failed: %v", err)
	}

	if raw1 == "" || raw2 == "" {
		t.Fatal("expected non-empty raw tokens")
	}
	if raw1 == raw2 {
		t.Fatal("expected distinct random opaque tokens")
	}
	if hash1 == hash2 {
		t.Fatal("expected distinct hashes for distinct tokens")
	}

	// Verify HashToken independently against stdlib SHA-256 hex digest.
	sum := sha256.Sum256([]byte(raw1))
	wantHash := hex.EncodeToString(sum[:])
	if hash1 != wantHash {
		t.Fatalf("hash mismatch: got %q, want %q", hash1, wantHash)
	}
	if HashToken(raw1) != wantHash {
		t.Fatalf("HashToken(%q) = %q, want %q", raw1, HashToken(raw1), wantHash)
	}
	if len(hash1) != 64 {
		t.Fatalf("expected 64-char hex SHA-256 digest, got %d", len(hash1))
	}
}

func TestCSRFSigner_BindsToSessionIDAndRejectsTampering(t *testing.T) {
	if _, err := NewCSRFSigner("too-short-secret"); err == nil {
		t.Fatal("expected error for secret shorter than 32 bytes")
	}

	secretA := "12345678901234567890123456789012"
	secretB := "abcdefghijklmnopqrstuvwxyz123456"

	signerA, err := NewCSRFSigner(secretA)
	if err != nil {
		t.Fatalf("NewCSRFSigner A failed: %v", err)
	}
	signerB, err := NewCSRFSigner(secretB)
	if err != nil {
		t.Fatalf("NewCSRFSigner B failed: %v", err)
	}

	sessionA := uuid.New()
	sessionB := uuid.New()

	if _, err := signerA.Sign(uuid.Nil); err == nil {
		t.Fatal("expected error signing for uuid.Nil")
	}

	token1, err := signerA.Sign(sessionA)
	if err != nil {
		t.Fatalf("Sign #1 failed: %v", err)
	}
	token2, err := signerA.Sign(sessionA)
	if err != nil {
		t.Fatalf("Sign #2 failed: %v", err)
	}
	if token1 == token2 {
		t.Fatal("expected unique nonce per signed CSRF token")
	}

	if !signerA.Verify(sessionA, token1) {
		t.Fatal("expected valid CSRF token to verify for matching session")
	}
	if signerA.Verify(sessionB, token1) {
		t.Fatal("expected CSRF token bound to sessionA to fail for sessionB")
	}
	if signerB.Verify(sessionA, token1) {
		t.Fatal("expected CSRF token signed by secretA to fail with secretB")
	}
	if signerA.Verify(uuid.Nil, token1) {
		t.Fatal("expected Verify to reject uuid.Nil")
	}

	// Deterministic tampering tests:
	// 1) Flip bit 0 of the final MAC char (unused trailing bit in 43-char base64url of 32 bytes).
	// 2) Flip a data bit in the nonce.
	// 3) Inject a newline that non-strict base64 decoders silently strip.
	noncePart, macPart, ok := strings.Cut(token1, ".")
	if !ok {
		t.Fatalf("expected dot-separated token, got %q", token1)
	}
	trailingBitMutated := noncePart + "." + macPart[:len(macPart)-1] + string(flipBase64URLChar(macPart[len(macPart)-1], 1))
	nonceMutated := string(flipBase64URLChar(noncePart[0], 1)) + noncePart[1:] + "." + macPart
	newlineInjected := noncePart + "." + macPart[:10] + "\n" + macPart[10:]

	for _, bad := range []string{
		"",
		"not-a-valid-token",
		"a.b.c",
		"!!!.???",
		trailingBitMutated,
		nonceMutated,
		newlineInjected,
	} {
		if signerA.Verify(sessionA, bad) {
			t.Fatalf("expected malformed/tampered token %q to fail verification", bad)
		}
	}
}

func TestValidatePasswordPolicy_Enforces8To72ByteBounds(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr error
	}{
		{"empty", "", ErrPasswordTooShort},
		{"7 bytes", strings.Repeat("a", 7), ErrPasswordTooShort},
		{"8 bytes exact min", strings.Repeat("a", 8), nil},
		{"72 bytes exact max", strings.Repeat("a", 72), nil},
		{"73 bytes exceeds max", strings.Repeat("a", 73), ErrPasswordTooLong},
		{"multi-byte utf8 exceeding 72 bytes", strings.Repeat("é", 37), ErrPasswordTooLong}, // 74 bytes
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePasswordPolicy(tc.raw)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidatePasswordPolicy(len=%d) = %v, want %v", len(tc.raw), err, tc.wantErr)
			}
		})
	}
}

func TestArgon2Hasher_ImplementsAuthbossHasherAndPHCRoundTrip(t *testing.T) {
	var _ authboss.Hasher = (*Argon2Hasher)(nil)

	params := fastTestArgon2Params()
	h, err := NewArgon2Hasher(params)
	if err != nil {
		t.Fatalf("NewArgon2Hasher failed: %v", err)
	}

	password := "correct-horse-battery-staple"
	hash1, err := h.GenerateHash(password)
	if err != nil {
		t.Fatalf("GenerateHash #1 failed: %v", err)
	}
	hash2, err := h.GenerateHash(password)
	if err != nil {
		t.Fatalf("GenerateHash #2 failed: %v", err)
	}

	if hash1 == hash2 {
		t.Fatal("expected unique random salt per hash")
	}
	wantPrefix := "$argon2id$v=19$m=1024,t=1,p=1$"
	if !strings.HasPrefix(hash1, wantPrefix) {
		t.Fatalf("expected PHC prefix %q, got %q", wantPrefix, hash1)
	}

	if err := h.CompareHashAndPassword(hash1, password); err != nil {
		t.Fatalf("expected matching password to succeed, got: %v", err)
	}
	if err := h.CompareHashAndPassword(hash1, "wrong-password-123"); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("expected ErrPasswordMismatch for wrong password, got: %v", err)
	}
	if err := h.CompareHashAndPassword(hash1, strings.Repeat("x", 73)); !errors.Is(err, ErrPasswordMismatch) {
		t.Fatalf("expected ErrPasswordMismatch for >72 byte password on compare, got: %v", err)
	}
	if _, err := h.GenerateHash("short"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("expected ErrPasswordTooShort on GenerateHash, got: %v", err)
	}
	if _, err := h.GenerateHash(strings.Repeat("x", 73)); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong on GenerateHash, got: %v", err)
	}
}

func TestArgon2Hasher_ParameterUpgradeCompatibilityAndNeedsRehash(t *testing.T) {
	oldParams := fastTestArgon2Params()
	oldHasher, err := NewArgon2Hasher(oldParams)
	if err != nil {
		t.Fatalf("NewArgon2Hasher(old) failed: %v", err)
	}

	newParams := fastTestArgon2Params()
	newParams.MemoryKiB = 2048
	newParams.Iterations = 2
	newHasher, err := NewArgon2Hasher(newParams)
	if err != nil {
		t.Fatalf("NewArgon2Hasher(new) failed: %v", err)
	}

	password := "daymark-upgrade-pass"
	oldHash, err := oldHasher.GenerateHash(password)
	if err != nil {
		t.Fatalf("oldHasher.GenerateHash failed: %v", err)
	}

	// Upgraded hasher must still verify hashes encoded with older parameters.
	if err := newHasher.CompareHashAndPassword(oldHash, password); err != nil {
		t.Fatalf("upgraded hasher failed to verify legacy hash: %v", err)
	}

	needs, err := newHasher.NeedsRehash(oldHash)
	if err != nil {
		t.Fatalf("NeedsRehash(oldHash) error: %v", err)
	}
	if !needs {
		t.Fatal("expected NeedsRehash(oldHash) == true for upgraded hasher")
	}

	newHash, err := newHasher.GenerateHash(password)
	if err != nil {
		t.Fatalf("newHasher.GenerateHash failed: %v", err)
	}
	needs, err = newHasher.NeedsRehash(newHash)
	if err != nil {
		t.Fatalf("NeedsRehash(newHash) error: %v", err)
	}
	if needs {
		t.Fatal("expected NeedsRehash(newHash) == false for current parameters")
	}
}

func TestArgon2Hasher_RejectsMalformedOrAbusivePHCHashes(t *testing.T) {
	h, err := NewArgon2Hasher(fastTestArgon2Params())
	if err != nil {
		t.Fatalf("NewArgon2Hasher failed: %v", err)
	}

	badHashes := []string{
		"",
		"$bcrypt$v=19$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=18$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",
		"$argon2id$v=19$m=1024,t=0,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",        // panic guard: t=0
		"$argon2id$v=19$m=1024,t=1,p=0$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",        // panic guard: p=0
		"$argon2id$v=19$m=1024,t=1,p=17$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",       // abusive parallelism
		"$argon2id$v=19$m=999999999,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",  // abusive memory
		"$argon2id$v=19$m=1024,t=999,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",     // abusive iterations
		"$argon2id$v=19$m=1024,t=1,p=1$!!!notbase64!!!$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",               // bad salt base64
		"$argon2id$v=19$m=1024,t=1,p=1$short$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g",                         // short salt
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$!!!notbase64!!!",                                    // bad hash base64
		"$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$c2hvcnQ",                                            // short hash (<16B)
	}

	for _, bad := range badHashes {
		if err := h.CompareHashAndPassword(bad, "valid-password"); !errors.Is(err, ErrInvalidHashFormat) {
			t.Fatalf("CompareHashAndPassword(%q) = %v, want ErrInvalidHashFormat", bad, err)
		}
		if _, err := h.NeedsRehash(bad); !errors.Is(err, ErrInvalidHashFormat) {
			t.Fatalf("NeedsRehash(%q) = %v, want ErrInvalidHashFormat", bad, err)
		}
	}
}

func TestArgon2Hasher_SemaphoreSaturationRespectsContextAndTimeout(t *testing.T) {
	params := fastTestArgon2Params()
	params.MaxConcurrency = 2
	params.AcquireTimeout = 50 * time.Millisecond

	h, err := NewArgon2Hasher(params)
	if err != nil {
		t.Fatalf("NewArgon2Hasher failed: %v", err)
	}
	existingHash, err := h.GenerateHash("valid-password-1")
	if err != nil {
		t.Fatalf("pre-generate hash failed: %v", err)
	}

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var active atomic.Int32
	var peak atomic.Int32

	h.deriveKey = func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
		cur := active.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		entered <- struct{}{}
		<-release
		active.Add(-1)
		return argon2.IDKey(password, salt, iterations, memory, threads, keyLen)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := h.HashContext(context.Background(), "valid-password-1")
			errs <- err
		}()
	}

	// Wait until both semaphore slots are actively occupied.
	<-entered
	<-entered

	// Caller 3: canceled context must fail immediately with context.Canceled.
	ctxCancel, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	if _, err := h.HashContext(ctxCancel, "valid-password-3"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on canceled waiter, got: %v", err)
	}

	// Caller 4: uncanceled HashContext waiting past AcquireTimeout must receive ErrHasherBusy.
	if _, err := h.HashContext(context.Background(), "valid-password-4"); !errors.Is(err, ErrHasherBusy) {
		t.Fatalf("expected ErrHasherBusy when semaphore saturated past timeout, got: %v", err)
	}

	// Caller 5: CompareContext (login path) waiting past AcquireTimeout must also receive ErrHasherBusy.
	if err := h.CompareContext(context.Background(), existingHash, "valid-password-1"); !errors.Is(err, ErrHasherBusy) {
		t.Fatalf("expected ErrHasherBusy for CompareContext when semaphore saturated, got: %v", err)
	}

	// Release active workers and confirm clean completion and bounded peak concurrency.
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("expected occupied hash calls to succeed, got: %v", err)
		}
	}
	if peak.Load() != 2 {
		t.Fatalf("expected peak concurrency == 2, got %d", peak.Load())
	}
}

func TestArgon2Hasher_DummyCompareAndConfigMapping(t *testing.T) {
	cfg := config.AuthConfig{
		Argon2MemoryKiB:    1024,
		Argon2Iterations:   1,
		Argon2Parallelism:  1,
		Argon2SaltLength:   16,
		Argon2KeyLength:    32,
		HashMaxConcurrency: 2,
		HashAcquireTimeout: 200 * time.Millisecond,
	}
	h, err := NewArgon2Hasher(Argon2ParamsFromConfig(cfg))
	if err != nil {
		t.Fatalf("NewArgon2Hasher from config failed: %v", err)
	}

	var calls atomic.Int32
	orig := h.deriveKey
	h.deriveKey = func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
		calls.Add(1)
		return orig(password, salt, iterations, memory, threads, keyLen)
	}

	if err := h.DummyCompare(context.Background()); err != nil {
		t.Fatalf("DummyCompare failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected DummyCompare to run 1 Argon2id derivation, got %d", calls.Load())
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.DummyCompare(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected DummyCompare to honor canceled context, got: %v", err)
	}
}

func TestArgon2Hasher_OversizedPasswordCompareRunsDummyDerivation(t *testing.T) {
	h, err := NewArgon2Hasher(fastTestArgon2Params())
	if err != nil {
		t.Fatalf("NewArgon2Hasher failed: %v", err)
	}
	encoded, err := h.GenerateHash("valid-password-123")
	if err != nil {
		t.Fatalf("GenerateHash failed: %v", err)
	}

	var calls atomic.Int32
	orig := h.deriveKey
	h.deriveKey = func(password, salt []byte, iterations, memory uint32, threads uint8, keyLen uint32) []byte {
		calls.Add(1)
		return orig(password, salt, iterations, memory, threads, keyLen)
	}

	for _, oversized := range []string{
		strings.Repeat("x", 73),
		strings.Repeat("é", 37), // 37 runes, 74 bytes
	} {
		before := calls.Load()
		err := h.CompareContext(context.Background(), encoded, oversized)
		if !errors.Is(err, ErrPasswordMismatch) {
			t.Fatalf("expected ErrPasswordMismatch for len=%d, got: %v", len(oversized), err)
		}
		if calls.Load() != before+1 {
			t.Fatalf("expected 1 dummy Argon2id derivation for oversized password (len=%d), got %d",
				len(oversized), calls.Load()-before)
		}
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.CompareContext(canceled, encoded, strings.Repeat("x", 73)); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on oversized CompareContext with canceled ctx, got: %v", err)
	}
}

func TestNewArgon2Hasher_RejectsInvalidParams(t *testing.T) {
	badCases := []struct {
		name   string
		mutate func(p *Argon2Params)
	}{
		{"low memory", func(p *Argon2Params) { p.MemoryKiB = 512 }},
		{"high memory", func(p *Argon2Params) { p.MemoryKiB = 512*1024 + 1 }},
		{"zero iterations", func(p *Argon2Params) { p.Iterations = 0 }},
		{"high iterations", func(p *Argon2Params) { p.Iterations = 21 }},
		{"zero parallelism", func(p *Argon2Params) { p.Parallelism = 0 }},
		{"high parallelism", func(p *Argon2Params) { p.Parallelism = 17 }},
		{"short salt", func(p *Argon2Params) { p.SaltLength = 8 }},
		{"long salt", func(p *Argon2Params) { p.SaltLength = 65 }},
		{"short key", func(p *Argon2Params) { p.KeyLength = 8 }},
		{"long key", func(p *Argon2Params) { p.KeyLength = 129 }},
		{"zero concurrency", func(p *Argon2Params) { p.MaxConcurrency = 0 }},
		{"non-positive timeout", func(p *Argon2Params) { p.AcquireTimeout = 0 }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			p := fastTestArgon2Params()
			tc.mutate(&p)
			if _, err := NewArgon2Hasher(p); !errors.Is(err, ErrInvalidHasherParam) {
				t.Fatalf("expected ErrInvalidHasherParam for %s, got: %v", tc.name, err)
			}
		})
	}
}

func BenchmarkArgon2Hasher_Generate(b *testing.B) {
	h, err := NewArgon2Hasher(defaultConfigArgon2Params(b))
	if err != nil {
		b.Fatalf("NewArgon2Hasher failed: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := h.GenerateHash("benchmark-daymark-password"); err != nil {
			b.Fatalf("GenerateHash failed: %v", err)
		}
	}
}

func BenchmarkArgon2Hasher_Compare(b *testing.B) {
	h, err := NewArgon2Hasher(defaultConfigArgon2Params(b))
	if err != nil {
		b.Fatalf("NewArgon2Hasher failed: %v", err)
	}
	encoded, err := h.GenerateHash("benchmark-daymark-password")
	if err != nil {
		b.Fatalf("GenerateHash setup failed: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := h.CompareHashAndPassword(encoded, "benchmark-daymark-password"); err != nil {
			b.Fatalf("CompareHashAndPassword failed: %v", err)
		}
	}
}
