package admin

import (
	"net/mail"
	"strings"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/pkg/hasher"
)

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateEmail(email string) error {
	if email == "" {
		return apperr.Invalid("email is required")
	}
	if len(email) > 254 {
		return apperr.Invalid("email is too long")
	}
	if _, err := mail.ParseAddress(email); err != nil {
		return apperr.Invalid("email is not valid")
	}
	return nil
}

func validatePassword(plain, confirm string) error {
	if len(plain) < hasher.MinLength {
		return apperr.Invalid("password must be at least %d characters", hasher.MinLength)
	}
	if len(plain) > hasher.MaxLength {
		return apperr.Invalid("password must be at most %d characters", hasher.MaxLength)
	}
	if plain != confirm {
		return apperr.Invalid("passwords do not match")
	}
	return nil
}

func validateName(value, field string) (string, error) {
	name := strings.TrimSpace(value)
	if name == "" {
		return "", apperr.Invalid("%s is required", field)
	}
	if len(name) > 200 {
		return "", apperr.Invalid("%s is too long", field)
	}
	return name, nil
}
