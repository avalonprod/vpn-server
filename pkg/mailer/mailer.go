// Package mailer — отправка писем по SMTP (например, Gmail).
package mailer

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"mime"
	"net/smtp"
	"strings"
)

// encodeHeader кодирует заголовок с кириллицей по RFC 2047.
func encodeHeader(value string) string {
	return mime.QEncoding.Encode("utf-8", value)
}

// Config — параметры SMTP-подключения.
// Для Gmail: host smtp.gmail.com, port 587, password — App Password.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
}

// Enabled сообщает, настроен ли SMTP.
func (c Config) Enabled() bool { return c.Host != "" }

// Mailer отправляет письма.
type Mailer struct {
	cfg Config
}

// New создаёт SMTP-отправщик. Если SMTP не настроен, письма пишутся в лог.
func New(cfg Config) *Mailer {
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.From == "" {
		cfg.From = cfg.Username
	}
	if cfg.FromName == "" {
		cfg.FromName = "VPN"
	}
	return &Mailer{cfg: cfg}
}

// Send отправляет HTML-письмо.
// Без настроенного SMTP письмо не уходит, а логируется — удобно на разработке.
func (m *Mailer) Send(ctx context.Context, to, subject, htmlBody string) error {
	if !m.cfg.Enabled() {
		slog.Warn("smtp is not configured, email was not sent",
			"to", to, "subject", subject, "body", htmlBody)
		return nil
	}

	msg := buildMessage(m.cfg.FromName, m.cfg.From, to, subject, htmlBody)
	addr := fmt.Sprintf("%s:%d", m.cfg.Host, m.cfg.Port)

	// Без логина авторизация не используется — это локальный релей на разработке.
	var auth smtp.Auth
	if m.cfg.Username != "" {
		auth = smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
	}

	// smtp.SendMail сам поднимает STARTTLS, если сервер его поддерживает.
	if err := smtp.SendMail(addr, auth, m.cfg.From, []string{to}, msg); err != nil {
		return fmt.Errorf("mailer: send: %w", err)
	}

	slog.Info("email sent", "to", to, "subject", subject)
	return nil
}

func buildMessage(fromName, from, to, subject, htmlBody string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s <%s>\r\n", encodeHeader(fromName), from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", encodeHeader(subject))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	// Тело с кириллицей кодируем в base64: SMTP рассчитан на 7 бит,
	// иначе часть серверов режет или искажает письмо.
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	b.WriteString(encodeBase64Body(htmlBody))
	return []byte(b.String())
}

// encodeBase64Body кодирует тело и режет на строки по 76 символов.
func encodeBase64Body(body string) string {
	const lineLen = 76

	encoded := base64.StdEncoding.EncodeToString([]byte(body))

	var b strings.Builder
	for len(encoded) > lineLen {
		b.WriteString(encoded[:lineLen])
		b.WriteString("\r\n")
		encoded = encoded[lineLen:]
	}
	b.WriteString(encoded)
	b.WriteString("\r\n")
	return b.String()
}
