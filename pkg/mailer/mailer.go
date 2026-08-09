package mailer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/resend/resend-go/v2"
)

const defaultTimeout = 15 * time.Second

type Config struct {
	APIKey   string
	From     string
	FromName string
	Timeout  time.Duration
}

func (c Config) Enabled() bool { return strings.TrimSpace(c.APIKey) != "" }

type Mailer struct {
	client *resend.Client
	from   string
	cfg    Config
}

func New(cfg Config) *Mailer {
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}

	m := &Mailer{cfg: cfg, from: sender(cfg.FromName, cfg.From)}
	if cfg.Enabled() {
		m.client = resend.NewClient(cfg.APIKey)
	}
	return m
}

func (m *Mailer) Send(ctx context.Context, to, subject, htmlBody string) error {
	if m.client == nil {
		slog.Warn("resend is not configured, email was not sent", "to", to, "subject", subject)
		return nil
	}

	if _, err := mail.ParseAddress(to); err != nil {
		return fmt.Errorf("mailer: recipient %q is not an address", to)
	}

	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()

	sent, err := m.client.Emails.SendWithContext(ctx, &resend.SendEmailRequest{
		From:    m.from,
		To:      []string{to},
		Subject: subject,
		Html:    htmlBody,
	})
	if err != nil {
		if errors.Is(err, resend.ErrRateLimit) {
			return fmt.Errorf("mailer: rate limited by resend, lower EMAIL_MAX_CONCURRENT: %w", err)
		}
		return fmt.Errorf("mailer: send to %s: %w", to, err)
	}

	slog.Info("email sent", "to", to, "subject", subject, "id", sent.Id)
	return nil
}

func sender(name, address string) string {
	address = strings.TrimSpace(address)
	name = strings.TrimSpace(name)

	if name == "" {
		return address
	}
	return (&mail.Address{Name: name, Address: address}).String()
}
