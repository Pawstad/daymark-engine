package logger

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

var keyNormalizer = strings.NewReplacer("-", "", "_", "")

var sensitiveKeyFragments = []string{
	"password",
	"secret",
	"token",
	"authorization",
	"cookie",
	"apikey",
	"dsn",
	"session",
	"credential",
	"privatekey",
	"signingkey",
	"jwt",
	"bearer",
}

func New(levelStr, appEnv string) *slog.Logger {
	return NewWithWriter(os.Stdout, levelStr, appEnv)
}

func NewWithWriter(w io.Writer, levelStr, appEnv string) *slog.Logger {
	if w == nil {
		w = io.Discard
	}

	opts := &slog.HandlerOptions{
		Level: parseLevel(levelStr),
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if isSensitiveKey(a.Key) || hasSensitiveGroup(groups) {
				return slog.String(a.Key, "[REDACTED]")
			}
			return a
		},
	}

	if appEnv == "development" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

func parseLevel(levelStr string) slog.Level {
	switch strings.ToLower(levelStr) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func hasSensitiveGroup(groups []string) bool {
	for _, g := range groups {
		if isSensitiveKey(g) {
			return true
		}
	}
	return false
}

func isSensitiveKey(key string) bool {
	normalized := keyNormalizer.Replace(strings.ToLower(key))
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(normalized, frag) {
			return true
		}
	}
	return false
}
