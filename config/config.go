package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/go-playground/validator/v10"
	"github.com/joho/godotenv"
)

type Config struct {
	App      AppConfig
	Log      LogConfig
	Auth     AuthConfig
	Database DatabaseConfig
	Redis    RedisConfig
}

type AppConfig struct {
	Name               string   `env:"APP_NAME" envDefault:"daymark-engine" validate:"required"`
	Env                string   `env:"APP_ENV" envDefault:"development" validate:"oneof=development test staging production"`
	Port               int      `env:"APP_PORT" envDefault:"8080" validate:"min=1,max=65535"`
	BaseURL            string   `env:"APP_BASE_URL" envDefault:"http://localhost:8080" validate:"required,url"`
	SwaggerEnabled     bool     `env:"SWAGGER_ENABLED" envDefault:"false"`
	CORSAllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS" envSeparator:","`
	TrustedProxies     []string `env:"APP_TRUSTED_PROXIES" envSeparator:","`
}

func (a AppConfig) Addr() string {
	return fmt.Sprintf(":%d", a.Port)
}

func (a AppConfig) IsProduction() bool {
	return a.Env == "production"
}

func (a AppConfig) IsDeployed() bool {
	return a.Env == "staging" || a.Env == "production"
}

type LogConfig struct {
	Level string `env:"LOG_LEVEL" envDefault:"info" validate:"oneof=debug info warn error"`
}

type AuthConfig struct {
	SessionSecret      string        `env:"AUTH_SESSION_SECRET" validate:"required,min=32"`
	CSRFSecret         string        `env:"AUTH_CSRF_SECRET" validate:"required,min=32"`
	AccessTokenTTL     time.Duration `env:"AUTH_ACCESS_TOKEN_TTL" envDefault:"15m" validate:"gt=0"`
	RefreshTokenTTL    time.Duration `env:"AUTH_REFRESH_TOKEN_TTL" envDefault:"720h" validate:"gt=0"`
	CookieSecure       bool          `env:"AUTH_COOKIE_SECURE" envDefault:"false"`
	CookieDomain       string        `env:"AUTH_COOKIE_DOMAIN"`
	Argon2MemoryKiB    uint32        `env:"AUTH_ARGON2_MEMORY_KIB" envDefault:"19456" validate:"min=1024,max=524288"`
	Argon2Iterations   uint32        `env:"AUTH_ARGON2_ITERATIONS" envDefault:"2" validate:"min=1,max=20"`
	Argon2Parallelism  uint8         `env:"AUTH_ARGON2_PARALLELISM" envDefault:"1" validate:"min=1,max=16"`
	Argon2SaltLength   uint32        `env:"AUTH_ARGON2_SALT_LENGTH" envDefault:"16" validate:"min=16,max=64"`
	Argon2KeyLength    uint32        `env:"AUTH_ARGON2_KEY_LENGTH" envDefault:"32" validate:"min=16,max=128"`
	HashMaxConcurrency int           `env:"AUTH_HASH_MAX_CONCURRENCY" envDefault:"4" validate:"min=1"`
	HashAcquireTimeout time.Duration `env:"AUTH_HASH_ACQUIRE_TIMEOUT" envDefault:"2s" validate:"gt=0"`
}

// LogValue masks secrets if AuthConfig is ever passed to slog.
func (a AuthConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("session_secret", "[REDACTED]"),
		slog.String("csrf_secret", "[REDACTED]"),
		slog.Duration("access_token_ttl", a.AccessTokenTTL),
		slog.Duration("refresh_token_ttl", a.RefreshTokenTTL),
		slog.Bool("cookie_secure", a.CookieSecure),
		slog.String("cookie_domain", a.CookieDomain),
		slog.Uint64("argon2_memory_kib", uint64(a.Argon2MemoryKiB)),
		slog.Uint64("argon2_iterations", uint64(a.Argon2Iterations)),
		slog.Uint64("argon2_parallelism", uint64(a.Argon2Parallelism)),
		slog.Uint64("argon2_salt_length", uint64(a.Argon2SaltLength)),
		slog.Uint64("argon2_key_length", uint64(a.Argon2KeyLength)),
		slog.Int("hash_max_concurrency", a.HashMaxConcurrency),
		slog.Duration("hash_acquire_timeout", a.HashAcquireTimeout),
	)
}

type DatabaseConfig struct {
	Host            string        `env:"DB_HOST" envDefault:"localhost" validate:"required"`
	Port            int           `env:"DB_PORT" envDefault:"5432" validate:"min=1,max=65535"`
	User            string        `env:"DB_USER" envDefault:"postgres" validate:"required"`
	Password        string        `env:"DB_PASSWORD" validate:"required"`
	Name            string        `env:"DB_NAME" envDefault:"daymark_dev" validate:"required"`
	SSLMode         string        `env:"DB_SSL_MODE" envDefault:"disable" validate:"oneof=disable require verify-ca verify-full"`
	PoolMode        string        `env:"DB_POOL_MODE" envDefault:"direct" validate:"oneof=direct transaction"`
	MaxConns        int32         `env:"DB_MAX_CONNS" envDefault:"10" validate:"min=1"`
	MinConns        int32         `env:"DB_MIN_CONNS" envDefault:"2" validate:"min=0"`
	MaxConnLifetime time.Duration `env:"DB_MAX_CONN_LIFETIME" envDefault:"1h" validate:"gt=0"`
	MaxConnIdleTime time.Duration `env:"DB_MAX_CONN_IDLE_TIME" envDefault:"30m" validate:"gt=0"`
}

// DSN builds a PostgreSQL connection string. Never log the returned string.
func (d DatabaseConfig) DSN() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(d.User, d.Password),
		Host:   net.JoinHostPort(d.Host, fmt.Sprintf("%d", d.Port)),
		Path:   d.Name,
	}
	q := u.Query()
	q.Set("sslmode", d.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// UseSimpleProtocol enables pgx simple protocol for Supabase Supavisor transaction pooling.
func (d DatabaseConfig) UseSimpleProtocol() bool {
	return d.PoolMode == "transaction"
}

// LogValue masks DB password if DatabaseConfig is ever passed to slog.
func (d DatabaseConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("host", d.Host),
		slog.Int("port", d.Port),
		slog.String("user", d.User),
		slog.String("password", "[REDACTED]"),
		slog.String("name", d.Name),
		slog.String("ssl_mode", d.SSLMode),
		slog.String("pool_mode", d.PoolMode),
		slog.Int("max_conns", int(d.MaxConns)),
		slog.Int("min_conns", int(d.MinConns)),
	)
}

type RedisConfig struct {
	Host     string `env:"REDIS_HOST" envDefault:"localhost" validate:"required"`
	Port     int    `env:"REDIS_PORT" envDefault:"6379" validate:"min=1,max=65535"`
	Password string `env:"REDIS_PASSWORD"`
	DB       int    `env:"REDIS_DB" envDefault:"0" validate:"min=0,max=15"`
}

func (r RedisConfig) Addr() string {
	return net.JoinHostPort(r.Host, fmt.Sprintf("%d", r.Port))
}

// LogValue masks Redis password if RedisConfig is ever passed to slog.
func (r RedisConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("host", r.Host),
		slog.Int("port", r.Port),
		slog.String("password", "[REDACTED]"),
		slog.Int("db", r.DB),
	)
}

// Load reads environment variables (loading ENV_FILE or .env outside production)
// and validates all required fields and environment invariants before startup.
func Load() (*Config, error) {
	if err := loadDotEnv(); err != nil {
		return nil, err
	}
	return parse(env.Options{})
}

func loadDotEnv() error {
	if os.Getenv("APP_ENV") == "production" {
		return nil
	}
	if envFile := strings.TrimSpace(os.Getenv("ENV_FILE")); envFile != "" {
		if err := godotenv.Load(envFile); err != nil {
			return fmt.Errorf("load env file %q: %w", envFile, err)
		}
		return nil
	}
	if err := godotenv.Load(".env"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load default .env: %w", err)
	}
	return nil
}

func parse(opts env.Options) (*Config, error) {
	var cfg Config
	if err := env.ParseWithOptions(&cfg, opts); err != nil {
		return nil, fmt.Errorf("parse env config: %w", err)
	}

	cfg.App.CORSAllowedOrigins = cleanStringSlice(cfg.App.CORSAllowedOrigins)
	cfg.App.TrustedProxies = cleanStringSlice(cfg.App.TrustedProxies)

	// Default localhost CORS only in non-deployed environments; never silently enable in staging/prod.
	if len(cfg.App.CORSAllowedOrigins) == 0 && !cfg.App.IsDeployed() {
		cfg.App.CORSAllowedOrigins = []string{"http://localhost:5173"}
	}

	// Never allow Swagger UI in production regardless of env flag.
	if cfg.App.IsProduction() {
		cfg.App.SwaggerEnabled = false
	}

	v := validator.New()
	if err := v.Struct(&cfg); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}

	if err := validateInvariants(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func validateInvariants(cfg *Config) error {
	if cfg.Database.MinConns > cfg.Database.MaxConns {
		return fmt.Errorf("validate config: DB_MIN_CONNS (%d) cannot exceed DB_MAX_CONNS (%d)",
			cfg.Database.MinConns, cfg.Database.MaxConns)
	}

	if cfg.Auth.RefreshTokenTTL <= cfg.Auth.AccessTokenTTL {
		return fmt.Errorf("validate config: AUTH_REFRESH_TOKEN_TTL (%s) must exceed AUTH_ACCESS_TOKEN_TTL (%s)",
			cfg.Auth.RefreshTokenTTL, cfg.Auth.AccessTokenTTL)
	}

	if cfg.App.IsDeployed() {
		if cfg.Database.SSLMode == "disable" {
			return errors.New("validate config: DB_SSL_MODE cannot be 'disable' in staging or production")
		}
		if !cfg.Auth.CookieSecure {
			return errors.New("validate config: AUTH_COOKIE_SECURE must be true in staging or production")
		}
		if cfg.Auth.SessionSecret == cfg.Auth.CSRFSecret {
			return errors.New("validate config: AUTH_SESSION_SECRET and AUTH_CSRF_SECRET must differ in staging or production")
		}
		if cfg.Auth.Argon2MemoryKiB < 19456 {
			return fmt.Errorf("validate config: AUTH_ARGON2_MEMORY_KIB (%d) must be at least 19456 in staging or production",
				cfg.Auth.Argon2MemoryKiB)
		}
		if cfg.Auth.Argon2Iterations < 2 {
			return fmt.Errorf("validate config: AUTH_ARGON2_ITERATIONS (%d) must be at least 2 in staging or production",
				cfg.Auth.Argon2Iterations)
		}
		if cfg.Auth.Argon2KeyLength < 32 {
			return fmt.Errorf("validate config: AUTH_ARGON2_KEY_LENGTH (%d) must be at least 32 in staging or production",
				cfg.Auth.Argon2KeyLength)
		}
		if hasPlaceholderPrefix(cfg.Auth.SessionSecret) || hasPlaceholderPrefix(cfg.Auth.CSRFSecret) {
			return errors.New("validate config: placeholder auth secrets are not allowed in staging or production")
		}
	}

	return nil
}

func hasPlaceholderPrefix(secret string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(secret)), "change-me")
}

func cleanStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, item := range in {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
