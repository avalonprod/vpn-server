package user

import (
	"net/mail"
	"strings"
	"unicode"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/organization"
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

func cleanUTM(in UTMReq) *organization.UTM {
	utm := organization.UTM{
		Source:   cleanUTMValue(in.Source),
		Medium:   cleanUTMValue(in.Medium),
		Campaign: cleanUTMValue(in.Campaign),
		Term:     cleanUTMValue(in.Term),
		Content:  cleanUTMValue(in.Content),
	}
	if utm == (organization.UTM{}) {
		return nil
	}
	return &utm
}

func cleanUTMValue(value string) string {
	visible := strings.Map(dropInvisible, value)
	runes := []rune(strings.TrimSpace(visible))
	if len(runes) > maxUTMLength {
		runes = runes[:maxUTMLength]
	}
	return strings.TrimSpace(string(runes))
}

func dropInvisible(r rune) rune {
	if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
		return -1
	}
	return r
}
