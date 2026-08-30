package user

import (
	"net/mail"
	"strings"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/pkg/hasher"
)

func normalizeEmail(email string) string {
	return strings.ToLower(canonicalEmail(email))
}

func NormalizeEmail(email string) string { return normalizeEmail(email) }

func canonicalEmail(email string) string {
	trimmed := strings.TrimSpace(email)

	parsed, err := mail.ParseAddress(trimmed)
	if err != nil {
		return trimmed
	}
	return parsed.Address
}

func validateEmail(email string) error {
	if email == "" {
		return apperr.Invalid("email is required")
	}
	if len(email) > 254 {
		return apperr.Invalid("email is too long")
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || !strings.EqualFold(parsed.Address, email) {
		return apperr.Invalid("email is not valid")
	}
	if strings.Count(email, "@") != 1 {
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

func validateContact(value string) (string, error) {
	contact := strings.TrimSpace(value)
	if contact == "" {
		return "", apperr.Invalid("contact is required")
	}
	if len([]rune(contact)) > maxContactLength {
		return "", apperr.Invalid("contact must be at most %d characters", maxContactLength)
	}
	if strings.ContainsFunc(contact, isControl) {
		return "", apperr.Invalid("contact must not contain control characters")
	}
	return contact, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }
