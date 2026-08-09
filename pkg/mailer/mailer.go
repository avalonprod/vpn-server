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

var ErrNotConfigured = errors.New("mailer: resend is not configured, set RESEND_API_KEY and EMAIL_FROM")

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

type Message struct {
	To             string
	Subject        string
	HTML           string
	IdempotencyKey string
}

func (m *Mailer) Send(ctx context.Context, msg Message) error {
	if m.client == nil {
		return ErrNotConfigured
	}

	if _, err := mail.ParseAddress(msg.To); err != nil {
		return fmt.Errorf("mailer: recipient %q is not an address", msg.To)
	}

	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()

	sent, err := m.client.Emails.SendWithOptions(ctx, &resend.SendEmailRequest{
		From:    m.from,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Html:    msg.HTML,
	}, &resend.SendEmailOptions{IdempotencyKey: msg.IdempotencyKey})
	if err != nil {
		if errors.Is(err, resend.ErrRateLimit) {
			return fmt.Errorf("mailer: rate limited by resend, lower EMAIL_MAX_CONCURRENT: %w", err)
		}
		return fmt.Errorf("mailer: send to %s: %w", msg.To, err)
	}

	slog.Info("email sent", "to", msg.To, "subject", msg.Subject, "id", sent.Id)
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
