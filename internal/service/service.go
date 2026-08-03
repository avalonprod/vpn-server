package service

import (
	"context"
	"sync"
	"time"

	"github.com/spaceszone/vpn-server/internal/store"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody string) error
}

type Config struct {
	InviteTTL       time.Duration
	ActivationTTL   time.Duration
	ResendCooldown  time.Duration
	PublicURL       string
	FrontendURL     string
	SupportEmail    string
	DefaultCurrency string
}

type Service struct {
	Auth      *AuthService
	Locations *LocationService

	background *sync.WaitGroup
}

func New(st *store.Store, mailer Mailer, tokens *jwt.Manager, cfg Config) *Service {
	if cfg.ActivationTTL <= 0 {
		cfg.ActivationTTL = 48 * time.Hour
	}
	if cfg.ResendCooldown <= 0 {
		cfg.ResendCooldown = 2 * time.Minute
	}
	if cfg.DefaultCurrency == "" {
		cfg.DefaultCurrency = "USD"
	}

	background := &sync.WaitGroup{}

	return &Service{
		Auth: &AuthService{
			store:      st,
			mailer:     mailer,
			tokens:     tokens,
			cfg:        cfg,
			background: background,
		},
		Locations:  &LocationService{store: st, cfg: cfg},
		background: background,
	}
}

func (s *Service) WaitBackground() {
	s.background.Wait()
}
