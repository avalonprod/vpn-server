// Package config читает настройки приложения из переменных окружения.
package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type HTTP struct {
	Addr         string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

type Mongo struct {
	URI      string
	Database string
	Timeout  time.Duration
}

type JWT struct {
	Secret string
	TTL    time.Duration
}

// SMTP — параметры почтового сервера (Gmail: smtp.gmail.com:587, App Password).
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	// Timeout — потолок на отправку одного письма.
	Timeout time.Duration
}

type Config struct {
	Env   string
	HTTP  HTTP
	Mongo Mongo
	JWT   JWT
	SMTP  SMTP

	// PublicURL — внешний адрес бэкенда, из него собирается ссылка активации.
	PublicURL string
	// FrontendCreatePasswordURL — страница фронтенда, где владелец задаёт пароль.
	// Именно сюда ведёт кнопка активации из письма (через backend).
	FrontendCreatePasswordURL string
	// FrontendLoginURL — форма логина. Туда уходят ошибки активации.
	FrontendLoginURL string

	InviteTTL     time.Duration
	ActivationTTL time.Duration
	// ResendCooldown — пауза между повторными отправками письма активации.
	ResendCooldown time.Duration

	// DefaultCurrency — валюта для локаций без явного поля currency.
	DefaultCurrency string
}

// Load читает .env (если есть) и собирает конфиг из окружения.
func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		Env: env("APP_ENV", "development"),
		HTTP: HTTP{
			Addr:         env("HTTP_ADDR", ":8080"),
			ReadTimeout:  envDuration("HTTP_READ_TIMEOUT", 10*time.Second),
			WriteTimeout: envDuration("HTTP_WRITE_TIMEOUT", 15*time.Second),
		},
		Mongo: Mongo{
			URI:      env("MONGO_URI", "mongodb://localhost:27017"),
			Database: env("MONGO_DB", "vpn"),
			Timeout:  envDuration("MONGO_TIMEOUT", 10*time.Second),
		},
		JWT: JWT{
			Secret: env("JWT_SECRET", ""),
			TTL:    envDuration("JWT_TTL", 24*time.Hour),
		},
		SMTP: SMTP{
			Host:     env("SMTP_HOST", ""),
			Port:     envInt("SMTP_PORT", 587),
			Username: env("SMTP_USERNAME", ""),
			Password: env("SMTP_PASSWORD", ""),
			From:     env("SMTP_FROM", ""),
			FromName: env("SMTP_FROM_NAME", "VPN"),
			Timeout:  envDuration("SMTP_TIMEOUT", 10*time.Second),
		},
		PublicURL:                 strings.TrimRight(env("APP_PUBLIC_URL", "http://localhost:8080"), "/"),
		FrontendCreatePasswordURL: env("FRONTEND_CREATE_PASSWORD_URL", "http://localhost:3000/create-password"),
		FrontendLoginURL:          env("FRONTEND_LOGIN_URL", "http://localhost:3000/login"),
		InviteTTL:                 envDuration("INVITE_TTL", 72*time.Hour),
		ActivationTTL:             envDuration("ACTIVATION_TTL", 48*time.Hour),
		ResendCooldown:            envDuration("ACTIVATION_RESEND_COOLDOWN", 60*time.Second),
		DefaultCurrency:           strings.ToUpper(env("DEFAULT_CURRENCY", "USD")),
	}

	if cfg.JWT.Secret == "" {
		return nil, errors.New("config: JWT_SECRET is required")
	}

	return cfg, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil {
		return d
	}
	if secs, err := strconv.Atoi(v); err == nil {
		return time.Duration(secs) * time.Second
	}
	return def
}
