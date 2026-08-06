package mailer

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

const defaultTimeout = 10 * time.Second

const (
	TLSAuto     = "auto"
	TLSImplicit = "implicit"
	TLSStartTLS = "starttls"
)

type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	Timeout  time.Duration
	TLS      string
}

func (c Config) implicitTLS() bool {
	switch c.TLS {
	case TLSImplicit:
		return true
	case TLSStartTLS:
		return false
	default:
		return c.Port == 465
	}
}

func (c Config) Enabled() bool { return c.Host != "" }

// requireTLS: раз настроены учётные данные, отправлять их открытым текстом
// нельзя ни при каких обстоятельствах. Явный SMTP_TLS=starttls тоже означает
// требование шифрования, а не пожелание.
func (c Config) requireTLS() bool {
	return c.Password != "" || c.TLS == TLSStartTLS
}

type Mailer struct {
	cfg Config
}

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
	if cfg.TLS == "" {
		cfg.TLS = TLSAuto
	}
	return &Mailer{cfg: cfg}
}

func (m *Mailer) Send(ctx context.Context, to, subject, htmlBody string) error {
	if !m.cfg.Enabled() {
		// Тело письма в лог не попадает: там ссылки активации и приглашений,
		// то есть действующие одноразовые токены.
		slog.Warn("smtp is not configured, email was not sent", "to", to, "subject", subject)
		return nil
	}

	if err := validateAddress(to); err != nil {
		return fmt.Errorf("mailer: %w", err)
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

func (m *Mailer) send(ctx context.Context, to string, msg []byte) error {
	addr := net.JoinHostPort(m.cfg.Host, fmt.Sprint(m.cfg.Port))

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}

	tlsConfig := &tls.Config{ServerName: m.cfg.Host}

	if m.cfg.implicitTLS() {
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("tls handshake: %w", err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer client.Close()

	encrypted := m.cfg.implicitTLS()
	if !encrypted {
		ok, _ := client.Extension("STARTTLS")
		switch {
		case ok:
			if err := client.StartTLS(tlsConfig); err != nil {
				return fmt.Errorf("starttls: %w", err)
			}
			encrypted = true
		case m.cfg.requireTLS():
			// Сервер не предложил STARTTLS. Это либо действительно открытый
			// сервер, либо посредник вырезал расширение из ответа EHLO — в обоих
			// случаях учётные данные и письмо ушли бы открытым текстом.
			return errors.New("server does not support STARTTLS and credentials must not be sent in clear text")
		}
	}

	if m.cfg.Username != "" {
		ok, _ := client.Extension("AUTH")
		if !ok {
			return errors.New("server does not advertise AUTH but credentials are configured")
		}
		if !encrypted {
			return errors.New("refusing to authenticate over an unencrypted connection")
		}

		auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("auth: %w", err)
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

func encodeHeader(value string) string {
	return mime.QEncoding.Encode("utf-8", value)
}

// validateAddress отсекает перевод строки в адресе: иначе значение попадает в
// заголовок письма и позволяет дописать свои — например скрытых получателей.
func validateAddress(address string) error {
	if address == "" {
		return errors.New("empty recipient address")
	}
	if strings.ContainsAny(address, "\r\n") {
		return errors.New("recipient address must not contain line breaks")
	}
	if _, err := mail.ParseAddress(address); err != nil {
		return fmt.Errorf("invalid recipient address: %w", err)
	}
	return nil
}

func buildMessage(fromName, from, to, subject, htmlBody string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s <%s>\r\n", encodeHeader(fromName), from)
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", encodeHeader(subject))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	b.WriteString(encodeBase64Body(htmlBody))
	return []byte(b.String())
}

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
