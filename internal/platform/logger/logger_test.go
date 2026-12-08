package logger

import (
	"bytes"
	"strings"
	"testing"
)

func TestLogger_RedactsSensitiveFields(t *testing.T) {
	var buf bytes.Buffer
	log := NewWithWriter(&buf, "debug", "production")

	log.Info("auth event",
		"user_id", "usr-123",
		"password", "super-secret-pass",
		"access_token", "raw-token-value",
		"authorization", "Bearer xyz",
		"cookie", "session=abc",
	)

	out := buf.String()
	for _, forbidden := range []string{"super-secret-pass", "raw-token-value", "Bearer xyz", "session=abc"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("sensitive value %q leaked into log output: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, "usr-123") || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("unexpected log output: %s", out)
	}
}
