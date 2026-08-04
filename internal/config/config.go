package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

const minJWTSecretLength = 16

type HTTP struct {
	Addr           string
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	IdleTimeout    time.Duration
	RequestTimeout time.Duration
	MaxBodyBytes   int64
	AllowedOrigins []string
}

type Mongo struct {
	URI      string
	Database string
	Timeout  time.Duration
}

type JWT struct {
	Secret         string
	AccessTokenTTL time.Duration
	RefreshTTL     time.Duration
}

type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	Timeout  time.Duration
	TLS      string
}

type Config struct {
	Env             string
	HTTP            HTTP
	Mongo           Mongo
	JWT             JWT
	SMTP            SMTP
	PublicURL       string
	FrontendURL     string
	SupportEmail    string
	VerificationTTL time.Duration
	InviteTTL       time.Duration
	ResendCooldown  time.Duration
	DefaultCurrency string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	requestTimeout := envDuration("HTTP_REQUEST_TIMEOUT", 20*time.Second)

	cfg := &Config{
		Env: env("APP_ENV", "development"),
		HTTP: HTTP{
			Addr:           env("HTTP_ADDR", ":8080"),
			ReadTimeout:    envDuration("HTTP_READ_TIMEOUT", 10*time.Second),
			WriteTimeout:   envDuration("HTTP_WRITE_TIMEOUT", requestTimeout+10*time.Second),
			IdleTimeout:    envDuration("HTTP_IDLE_TIMEOUT", 60*time.Second),
			RequestTimeout: requestTimeout,
			MaxBodyBytes:   int64(envInt("HTTP_MAX_BODY_BYTES", 1<<20)),
			AllowedOrigins: envList("CORS_ALLOWED_ORIGINS", []string{"*"}),
		},
		Mongo: Mongo{
			URI:      env("MONGO_URI", "mongodb://localhost:27017"),
			Database: env("MONGO_DB", "vpn"),
			Timeout:  envDuration("MONGO_TIMEOUT", 10*time.Second),
		},
		JWT: JWT{
			Secret:         env("JWT_SECRET", ""),
			AccessTokenTTL: envDuration("ACCESS_TOKEN_TTL", 15*time.Minute),
			RefreshTTL:     envDuration("REFRESH_TOKEN_TTL", 30*24*time.Hour),
		},
		SMTP: SMTP{
			Host:     env("SMTP_HOST", ""),
			Port:     envInt("SMTP_PORT", 587),
			Username: env("SMTP_USERNAME", ""),
			Password: env("SMTP_PASSWORD", ""),
			From:     env("SMTP_FROM", ""),
			FromName: env("SMTP_FROM_NAME", "VPN"),
			Timeout:  envDuration("SMTP_TIMEOUT", 10*time.Second),
			TLS:      strings.ToLower(env("SMTP_TLS", "auto")),
		},
		PublicURL:       strings.TrimRight(env("APP_PUBLIC_URL", "http://localhost:8080"), "/"),
		FrontendURL:     strings.TrimRight(env("FRONTEND_URL", "http://localhost:3000"), "/"),
		SupportEmail:    normalizeEmail(env("SUPPORT_EMAIL", "")),
		VerificationTTL: envDuration("VERIFICATION_TTL", 48*time.Hour),
		InviteTTL:       envDuration("INVITE_TTL", 72*time.Hour),
		ResendCooldown:  envDuration("VERIFICATION_RESEND_COOLDOWN", 2*time.Minute),
		DefaultCurrency: strings.ToUpper(env("DEFAULT_CURRENCY", "USD")),
	}

	if cfg.SupportEmail == "" {
		cfg.SupportEmail = normalizeEmail(cfg.SMTP.From)
	}
	if cfg.SupportEmail == "" {
		cfg.SupportEmail = normalizeEmail(cfg.SMTP.Username)
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if c.JWT.Secret == "" {
		return errors.New("config: JWT_SECRET is required")
	}
	if len(c.JWT.Secret) < minJWTSecretLength {
		return errors.New("config: JWT_SECRET must be at least 16 characters")
	}
	if c.JWT.AccessTokenTTL <= 0 {
		return errors.New("config: ACCESS_TOKEN_TTL must be positive")
	}
	if c.JWT.RefreshTTL <= c.JWT.AccessTokenTTL {
		return errors.New("config: REFRESH_TOKEN_TTL must be longer than ACCESS_TOKEN_TTL")
	}
	if c.Mongo.URI == "" || c.Mongo.Database == "" {
		return errors.New("config: MONGO_URI and MONGO_DB are required")
	}
	if c.PublicURL == "" {
		return errors.New("config: APP_PUBLIC_URL is required")
	}
	return nil
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envList(key string, def []string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return def
	}
	return out
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && v > 0 {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return def
}

func normalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
