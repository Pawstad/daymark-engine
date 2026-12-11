package logger

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestLogger_RedactsSensitiveFieldsAndGroups(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "debug", "production")

	log.Info("auth event",
		"user_id", "usr-123",
		"password", "super-secret-pass",
		"access_token", "raw-token-value",
		"authorization", "Bearer xyz",
		"cookie", "session=abc",
		"dsn", "postgres://user:dbpass@localhost/db",
		"X-Api-Key", "api-key-999",
		slog.Group("credentials", "raw", "grouped-secret-val"),
	)
	log.WithGroup("token").Info("nested group", "value", "with-group-secret")

	out := buf.String()
	for _, forbidden := range []string{
		"super-secret-pass",
		"raw-token-value",
		"Bearer xyz",
		"session=abc",
		"dbpass",
		"api-key-999",
		"grouped-secret-val",
		"with-group-secret",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("sensitive value %q leaked into log output: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, "usr-123") || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("unexpected log output: %s", out)
	}
}

func TestLogger_DevelopmentUsesTextFormatAndNilWriterSafe(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "info", "development")
	log.Info("dev message", "secret", "should-hide")

	out := buf.String()
	if json.Valid([]byte(strings.TrimSpace(out))) {
		t.Fatalf("expected non-JSON text handler in development, got: %s", out)
	}
	if strings.Contains(out, "should-hide") || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("expected redacted text output, got: %s", out)
	}

	// Nil writer must not panic.
	NewWithWriter(nil, "warn", "production").Warn("discarded safely")
}
