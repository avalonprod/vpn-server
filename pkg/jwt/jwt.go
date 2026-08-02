package jwt

import (
	"errors"
	"fmt"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"
)

var ErrInvalidToken = errors.New("jwt: invalid token")

type Claims struct {
	Subject        string
	OrganizationID string
	Role           string
	ExpiresAt      time.Time
}

type Manager struct {
	secret []byte
	ttl    time.Duration
}

func New(secret string, ttl time.Duration) *Manager {
	return &Manager{secret: []byte(secret), ttl: ttl}
}

func (m *Manager) TTL() time.Duration { return m.ttl }

type claims struct {
	jwtlib.RegisteredClaims
	OrganizationID string `json:"org"`
	Role           string `json:"role"`
}

func (m *Manager) Issue(subject, organizationID, role string, issuedAt time.Time) (string, time.Time, error) {
	expiresAt := issuedAt.Add(m.ttl)

	payload := &claims{
		RegisteredClaims: jwtlib.RegisteredClaims{
			Subject:   subject,
			IssuedAt:  jwtlib.NewNumericDate(issuedAt),
			ExpiresAt: jwtlib.NewNumericDate(expiresAt),
		},
		OrganizationID: organizationID,
		Role:           role,
	}

	signed, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, payload).SignedString(m.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("jwt: sign: %w", err)
	}
	return signed, expiresAt, nil
}

func (m *Manager) Parse(raw string) (*Claims, error) {
	parsed := &claims{}

	token, err := jwtlib.ParseWithClaims(raw, parsed, func(t *jwtlib.Token) (any, error) {
		return m.secret, nil
	}, jwtlib.WithValidMethods([]string{jwtlib.SigningMethodHS256.Alg()}))
	if err != nil || !token.Valid {
		return nil, ErrInvalidToken
	}

	out := &Claims{
		Subject:        parsed.Subject,
		OrganizationID: parsed.OrganizationID,
		Role:           parsed.Role,
	}
	if parsed.ExpiresAt != nil {
		out.ExpiresAt = parsed.ExpiresAt.Time
	}
	return out, nil
}
