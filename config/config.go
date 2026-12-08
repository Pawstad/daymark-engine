package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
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
	CORSAllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS" envSeparator:"," envDefault:"http://localhost:5173"`
}

func (a AppConfig) Addr() string {
	return fmt.Sprintf(":%d", a.Port)
}

func (a AppConfig) IsProduction() bool {
	return a.Env == "production"
}

type LogConfig struct {
	Level string `env:"LOG_LEVEL" envDefault:"info" validate:"oneof=debug info warn error"`
}

type AuthConfig struct {
	SessionSecret   string        `env:"AUTH_SESSION_SECRET" validate:"required,min=32"`
	CSRFSecret      string        `env:"AUTH_CSRF_SECRET" validate:"required,min=32"`
	AccessTokenTTL  time.Duration `env:"AUTH_ACCESS_TOKEN_TTL" envDefault:"15m" validate:"gt=0"`
	RefreshTokenTTL time.Duration `env:"AUTH_REFRESH_TOKEN_TTL" envDefault:"720h" validate:"gt=0"`
	CookieSecure    bool          `env:"AUTH_COOKIE_SECURE" envDefault:"false"`
	CookieDomain    string        `env:"AUTH_COOKIE_DOMAIN"`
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

type RedisConfig struct {
	Host     string `env:"REDIS_HOST" envDefault:"localhost" validate:"required"`
	Port     int    `env:"REDIS_PORT" envDefault:"6379" validate:"min=1,max=65535"`
	Password string `env:"REDIS_PASSWORD"`
	DB       int    `env:"REDIS_DB" envDefault:"0" validate:"min=0,max=15"`
}

func (r RedisConfig) Addr() string {
	return net.JoinHostPort(r.Host, fmt.Sprintf("%d", r.Port))
}

// Load reads environment variables (loading .env if ENV_FILE or local .env exists outside production)
// and validates all required fields before startup.
func Load() (*Config, error) {
	if os.Getenv("APP_ENV") != "production" {
		if envFile := os.Getenv("ENV_FILE"); envFile != "" {
			_ = godotenv.Load(envFile)
		} else {
			_ = godotenv.Load(".env")
		}
	}

	var cfg Config
	if err := env.Parse(&cfg); err != nil {
		return nil, fmt.Errorf("parse env config: %w", err)
	}

	// Never allow Swagger UI in production regardless of env flag.
	if cfg.App.IsProduction() {
		cfg.App.SwaggerEnabled = false
	}

	v := validator.New()
	if err := v.Struct(&cfg); err != nil {
		return nil, fmt.Errorf("validate config: %w", err)
	}

	if cfg.Database.MinConns > cfg.Database.MaxConns {
		return nil, fmt.Errorf("validate config: DB_MIN_CONNS (%d) cannot exceed DB_MAX_CONNS (%d)",
			cfg.Database.MinConns, cfg.Database.MaxConns)
	}

	return &cfg, nil
}
