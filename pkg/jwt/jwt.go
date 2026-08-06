package jwt

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	minSigningKeyLength = 16
	claimIssuedAtMillis = "iat_ms"
)

var ErrInvalidToken = errors.New("invalid token")

// Claims — то, что вытаскивается из access-токена: кому он выдан и когда.
// Время выпуска нужно, чтобы обесценить токены, выданные до смены пароля.
type Claims struct {
	Subject  string
	IssuedAt time.Time
}

type TokenManager interface {
	NewJWT(subject string, ttl time.Duration) (string, error)
	Parse(accessToken string) (Claims, error)
}

type Manager struct {
	signingKey string
}

func NewManager(signingKey string) (*Manager, error) {
	if signingKey == "" {
		return nil, errors.New("empty signing key")
	}
	if len(signingKey) < minSigningKeyLength {
		return nil, fmt.Errorf("signing key must be at least %d characters", minSigningKeyLength)
	}

	return &Manager{signingKey: signingKey}, nil
}

func (m *Manager) NewJWT(subject string, ttl time.Duration) (string, error) {
	if subject == "" {
		return "", errors.New("empty subject")
	}

	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": subject,
		"iat": now.Unix(),
		"exp": now.Add(ttl).Unix(),
		// Стандартный iat округлён до секунды, и по нему нельзя понять, выдан
		// токен до или после смены пароля, случившейся в ту же секунду.
		// Своё поле с миллисекундами убирает эту неоднозначность.
		claimIssuedAtMillis: now.UnixMilli(),
	})

	return token.SignedString([]byte(m.signingKey))
}

func (m *Manager) Parse(accessToken string) (Claims, error) {
	token, err := jwt.Parse(accessToken, func(token *jwt.Token) (any, error) {
		return []byte(m.signingKey), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil {
		return Claims{}, err
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return Claims{}, ErrInvalidToken
	}

	subject, ok := claims["sub"].(string)
	if !ok || subject == "" {
		return Claims{}, ErrInvalidToken
	}

	issuedAt, err := issuedAtOf(claims)
	if err != nil {
		return Claims{}, err
	}

	return Claims{Subject: subject, IssuedAt: issuedAt}, nil
}

func issuedAtOf(claims jwt.MapClaims) (time.Time, error) {
	if millis, ok := claims[claimIssuedAtMillis].(float64); ok {
		return time.UnixMilli(int64(millis)).UTC(), nil
	}

	issuedAt, err := claims.GetIssuedAt()
	if err != nil || issuedAt == nil {
		return time.Time{}, ErrInvalidToken
	}
	return issuedAt.Time.UTC(), nil
}
