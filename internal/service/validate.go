package service

import (
	"net/mail"
	"strings"

	"github.com/spaceszone/vpn-server/pkg/password"
)

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func normalizeCurrency(currency string) string {
	return strings.ToUpper(strings.TrimSpace(currency))
}

func validateEmail(email string) error {
	if email == "" {
		return invalid("email is required")
	}
	if len(email) > 254 {
		return invalid("email is too long")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return invalid("email is not valid")
	}
	return nil
}

func validatePassword(plain, confirm string) error {
	if len(plain) < password.MinLength {
		return invalid("password must be at least %d characters", password.MinLength)
	}
	if len(plain) > password.MaxLength {
		return invalid("password must be at most %d characters", password.MaxLength)
	}
	if plain != confirm {
		return invalid("passwords do not match")
	}
	return nil
}

func validateName(value, field string) (string, error) {
	name := strings.TrimSpace(value)
	if name == "" {
		return "", invalid("%s is required", field)
	}
	if len(name) > 200 {
		return "", invalid("%s is too long", field)
	}
	return name, nil
}
