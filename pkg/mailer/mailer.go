// Package mailer — отправка писем по SMTP (например, Gmail).
package mailer

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// defaultTimeout — потолок на всю отправку: соединение, TLS и передачу письма.
// Без него net/smtp может висеть до таймаутов операционной системы.
const defaultTimeout = 10 * time.Second

// Config — параметры SMTP-подключения.
// Для Gmail: host smtp.gmail.com, port 587, password — App Password.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	Timeout  time.Duration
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
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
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

	ctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	defer cancel()

	msg := buildMessage(m.cfg.FromName, m.cfg.From, to, subject, htmlBody)
	if err := m.send(ctx, to, msg); err != nil {
		return fmt.Errorf("mailer: send: %w", err)
	}

	slog.Info("email sent", "to", to, "subject", subject)
	return nil
}

// send повторяет логику smtp.SendMail, но с таймаутами на все операции.
func (m *Mailer) send(ctx context.Context, to string, msg []byte) error {
	addr := net.JoinHostPort(m.cfg.Host, fmt.Sprint(m.cfg.Port))

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer conn.Close()

	// Дедлайн соединения закрывает и подвисания уже после установки связи.
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer client.Close()

	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: m.cfg.Host}); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}

	// Без логина авторизация не используется — это локальный релей на разработке.
	if m.cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("auth: %w", err)
			}
		}
	}

	if err := client.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("rcpt to: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close body: %w", err)
	}

	return client.Quit()
}

// encodeHeader кодирует заголовок с кириллицей по RFC 2047.
func encodeHeader(value string) string {
	return mime.QEncoding.Encode("utf-8", value)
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
