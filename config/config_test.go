package config

import (
	"strings"
	"testing"
)

func setValidEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_SESSION_SECRET", "12345678901234567890123456789012")
	t.Setenv("AUTH_CSRF_SECRET", "abcdefghijklmnopqrstuvwxyz123456")
	t.Setenv("DB_PASSWORD", "secret")
}

func TestLoad_ValidConfig(t *testing.T) {
	setValidEnv(t)
	t.Setenv("DB_POOL_MODE", "transaction")
	t.Setenv("SWAGGER_ENABLED", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
	if !cfg.Database.UseSimpleProtocol() {
		t.Fatal("expected UseSimpleProtocol() == true for transaction pool mode")
	}
	if !strings.Contains(cfg.Database.DSN(), "sslmode=disable") {
		t.Fatalf("unexpected DSN: %s", cfg.Database.DSN())
	}
}

func TestLoad_MissingRequiredFails(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_SESSION_SECRET", "too-short")
	t.Setenv("AUTH_CSRF_SECRET", "too-short")
	t.Setenv("DB_PASSWORD", "")

	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid/missing required env vars, got nil")
	}
}

func TestLoad_ProductionForcesSwaggerOff(t *testing.T) {
	setValidEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("SWAGGER_ENABLED", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.App.SwaggerEnabled {
		t.Fatal("expected SwaggerEnabled to be forced false in production")
	}
}
