// Package service содержит бизнес-логику админ-панели.
package service

import (
	"time"

	"github.com/spaceszone/vpn-server/internal/store"
)

// Config — настройки сервисов.
type Config struct {
	JWTSecret string
	JWTTTL    time.Duration
	InviteTTL time.Duration

	// ActivationTTL — срок жизни ссылки активации из письма.
	ActivationTTL time.Duration
	// ResendCooldown — пауза между повторными отправками письма активации.
	ResendCooldown time.Duration
	// PublicURL — внешний адрес бэкенда для ссылки активации.
	PublicURL string
	// FrontendCreatePasswordURL — страница создания пароля на фронтенде.
	FrontendCreatePasswordURL string
	// FrontendLoginURL — форма логина на фронтенде.
	FrontendLoginURL string
	// DefaultCurrency — валюта для локаций, у которых поле currency не задано.
	DefaultCurrency string
}

// Service — точка доступа ко всем сервисам приложения.
type Service struct {
	Auth      *AuthService
	Admins    *AdminService
	Users     *UserService
	Servers   *ServerService
	Locations *LocationService
}

// New собирает сервисы поверх хранилища и почты.
func New(st *store.Store, mailer Mailer, cfg Config) *Service {
	if cfg.JWTTTL <= 0 {
		cfg.JWTTTL = 24 * time.Hour
	}
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = 72 * time.Hour
	}
	if cfg.ActivationTTL <= 0 {
		cfg.ActivationTTL = 48 * time.Hour
	}
	if cfg.ResendCooldown <= 0 {
		cfg.ResendCooldown = 60 * time.Second
	}
	if cfg.DefaultCurrency == "" {
		cfg.DefaultCurrency = "USD"
	}

	return &Service{
		Auth:      &AuthService{store: st, mailer: mailer, cfg: cfg},
		Admins:    &AdminService{store: st, cfg: cfg},
		Users:     &UserService{store: st},
		Servers:   &ServerService{store: st},
		Locations: &LocationService{store: st, cfg: cfg},
	}
}

// FrontendLoginURL — адрес формы логина на фронтенде.
func (s *AuthService) FrontendLoginURL() string { return s.cfg.FrontendLoginURL }

// FrontendCreatePasswordURL — адрес страницы создания пароля на фронтенде.
func (s *AuthService) FrontendCreatePasswordURL() string { return s.cfg.FrontendCreatePasswordURL }
