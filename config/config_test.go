package config

import (
	"bytes"
	"log/slog"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caarlos0/env/v11"
)

func baseTestEnv() map[string]string {
	return map[string]string{
		"APP_ENV":             "test",
		"AUTH_SESSION_SECRET": "12345678901234567890123456789012",
		"AUTH_CSRF_SECRET":    "abcdefghijklmnopqrstuvwxyz123456",
		"DB_PASSWORD":         "secret-pass",
	}
}

func prodTestEnv() map[string]string {
	m := baseTestEnv()
	m["APP_ENV"] = "production"
	m["DB_SSL_MODE"] = "require"
	m["AUTH_COOKIE_SECURE"] = "true"
	return m
}

func parseMap(m map[string]string) (*Config, error) {
	return parse(env.Options{Environment: m})
}

func TestParse_ValidDevAndTransactionPool(t *testing.T) {
	m := baseTestEnv()
	m["DB_POOL_MODE"] = "transaction"
	m["SWAGGER_ENABLED"] = "true"
	m["DB_PASSWORD"] = "p@ss:w/ord#1"

	cfg, err := parseMap(m)
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
	if !cfg.Database.UseSimpleProtocol() {
		t.Fatal("expected UseSimpleProtocol() == true for transaction pool mode")
	}
	if !strings.Contains(cfg.Database.DSN(), "sslmode=disable") {
		t.Fatalf("unexpected DSN: %s", cfg.Database.DSN())
	}
	if !strings.Contains(cfg.Database.DSN(), "p%40ss%3Aw%2Ford%231") {
		t.Fatalf("expected URL-encoded password in DSN, got: %s", cfg.Database.DSN())
	}
	if cfg.Auth.Argon2MemoryKiB != 19456 || cfg.Auth.Argon2Iterations != 2 || cfg.Auth.Argon2Parallelism != 1 {
		t.Fatalf("unexpected argon2 defaults: m=%d t=%d p=%d",
			cfg.Auth.Argon2MemoryKiB, cfg.Auth.Argon2Iterations, cfg.Auth.Argon2Parallelism)
	}
	if cfg.Auth.Argon2SaltLength != 16 || cfg.Auth.Argon2KeyLength != 32 {
		t.Fatalf("unexpected argon2 salt/key defaults: salt=%d key=%d",
			cfg.Auth.Argon2SaltLength, cfg.Auth.Argon2KeyLength)
	}
	if cfg.Auth.HashMaxConcurrency != 4 || cfg.Auth.HashAcquireTimeout != 2*time.Second {
		t.Fatalf("unexpected hasher concurrency defaults: max=%d timeout=%s",
			cfg.Auth.HashMaxConcurrency, cfg.Auth.HashAcquireTimeout)
	}
	if len(cfg.App.CORSAllowedOrigins) != 1 || cfg.App.CORSAllowedOrigins[0] != "http://localhost:5173" {
		t.Fatalf("expected dev localhost CORS default, got %v", cfg.App.CORSAllowedOrigins)
	}
}

func TestParse_SingleFieldValidationFailures(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m map[string]string)
	}{
		{
			name:   "missing DB_PASSWORD",
			mutate: func(m map[string]string) { delete(m, "DB_PASSWORD") },
		},
		{
			name:   "empty DB_PASSWORD",
			mutate: func(m map[string]string) { m["DB_PASSWORD"] = "" },
		},
		{
			name:   "short AUTH_SESSION_SECRET",
			mutate: func(m map[string]string) { m["AUTH_SESSION_SECRET"] = "short" },
		},
		{
			name:   "short AUTH_CSRF_SECRET",
			mutate: func(m map[string]string) { m["AUTH_CSRF_SECRET"] = "short" },
		},
		{
			name: "DB_MIN_CONNS exceeds DB_MAX_CONNS",
			mutate: func(m map[string]string) {
				m["DB_MIN_CONNS"] = "20"
				m["DB_MAX_CONNS"] = "10"
			},
		},
		{
			name: "refresh TTL not greater than access TTL",
			mutate: func(m map[string]string) {
				m["AUTH_ACCESS_TOKEN_TTL"] = "1h"
				m["AUTH_REFRESH_TOKEN_TTL"] = "1h"
			},
		},
		{
			name:   "invalid DB_POOL_MODE",
			mutate: func(m map[string]string) { m["DB_POOL_MODE"] = "bogus" },
		},
		{
			name:   "AUTH_ARGON2_MEMORY_KIB below 1024",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_MEMORY_KIB"] = "512" },
		},
		{
			name:   "AUTH_ARGON2_MEMORY_KIB above 524288",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_MEMORY_KIB"] = "1048576" },
		},
		{
			name:   "AUTH_ARGON2_ITERATIONS above 20",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_ITERATIONS"] = "21" },
		},
		{
			name:   "AUTH_ARGON2_PARALLELISM above 16",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_PARALLELISM"] = "17" },
		},
		{
			name:   "AUTH_ARGON2_SALT_LENGTH below 16",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_SALT_LENGTH"] = "8" },
		},
		{
			name:   "AUTH_ARGON2_SALT_LENGTH above 64",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_SALT_LENGTH"] = "65" },
		},
		{
			name:   "AUTH_ARGON2_KEY_LENGTH above 128",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_KEY_LENGTH"] = "129" },
		},
		{
			name:   "AUTH_HASH_MAX_CONCURRENCY zero",
			mutate: func(m map[string]string) { m["AUTH_HASH_MAX_CONCURRENCY"] = "0" },
		},
		{
			name:   "AUTH_HASH_ACQUIRE_TIMEOUT non-positive",
			mutate: func(m map[string]string) { m["AUTH_HASH_ACQUIRE_TIMEOUT"] = "0s" },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := maps.Clone(baseTestEnv())
			tc.mutate(m)
			if _, err := parseMap(m); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestParse_ProductionHardening(t *testing.T) {
	t.Run("valid production forces Swagger off and does not default localhost CORS", func(t *testing.T) {
		m := prodTestEnv()
		m["SWAGGER_ENABLED"] = "true"
		m["CORS_ALLOWED_ORIGINS"] = ""

		cfg, err := parseMap(m)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.App.SwaggerEnabled {
			t.Fatal("expected SwaggerEnabled forced false in production")
		}
		if len(cfg.App.CORSAllowedOrigins) != 0 {
			t.Fatalf("expected empty CORS origins in production when unset, got %v", cfg.App.CORSAllowedOrigins)
		}
	})

	prodFailures := []struct {
		name   string
		mutate func(m map[string]string)
	}{
		{
			name:   "DB_SSL_MODE disable rejected in prod",
			mutate: func(m map[string]string) { m["DB_SSL_MODE"] = "disable" },
		},
		{
			name:   "AUTH_COOKIE_SECURE false rejected in prod",
			mutate: func(m map[string]string) { m["AUTH_COOKIE_SECURE"] = "false" },
		},
		{
			name: "identical session and CSRF secrets rejected in prod",
			mutate: func(m map[string]string) {
				m["AUTH_CSRF_SECRET"] = m["AUTH_SESSION_SECRET"]
			},
		},
		{
			name: "placeholder secret rejected in staging",
			mutate: func(m map[string]string) {
				m["APP_ENV"] = "staging"
				m["AUTH_SESSION_SECRET"] = "change-me-to-a-32-byte-minimum-secret-key"
			},
		},
		{
			name:   "weak AUTH_ARGON2_MEMORY_KIB rejected in prod",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_MEMORY_KIB"] = "4096" },
		},
		{
			name:   "weak AUTH_ARGON2_ITERATIONS rejected in prod",
			mutate: func(m map[string]string) { m["AUTH_ARGON2_ITERATIONS"] = "1" },
		},
		{
			name:   "weak AUTH_ARGON2_KEY_LENGTH rejected in staging",
			mutate: func(m map[string]string) { m["APP_ENV"] = "staging"; m["AUTH_ARGON2_KEY_LENGTH"] = "16" },
		},
	}

	for _, tc := range prodFailures {
		t.Run(tc.name, func(t *testing.T) {
			m := maps.Clone(prodTestEnv())
			tc.mutate(m)
			if _, err := parseMap(m); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestLoadDotEnv_ExplicitMissingFileReturnsError(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("ENV_FILE", filepath.Join(t.TempDir(), "does-not-exist.env"))

	if err := loadDotEnv(); err == nil {
		t.Fatal("expected error when explicit ENV_FILE does not exist")
	}
}

func TestConfig_LogValueMasksSecrets(t *testing.T) {
	m := baseTestEnv()
	m["REDIS_PASSWORD"] = "redis-top-secret"
	cfg, err := parseMap(m)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	log.Info("loaded config", "auth", cfg.Auth, "db", cfg.Database, "redis", cfg.Redis)

	out := buf.String()
	for _, secret := range []string{cfg.Auth.SessionSecret, cfg.Auth.CSRFSecret, cfg.Database.Password, cfg.Redis.Password} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked through LogValue: %s", secret, out)
		}
	}
}
