package service

import (
	"strings"
	"testing"
)

func TestValidateEmail(t *testing.T) {
	valid := []string{"user@acme.com", "user.name+tag@acme.co.uk"}
	for _, email := range valid {
		if err := validateEmail(email); err != nil {
			t.Errorf("%q must be valid: %v", email, err)
		}
	}

	invalidEmails := []string{"", "not-an-email", "@acme.com", "user@", strings.Repeat("a", 250) + "@acme.com"}
	for _, email := range invalidEmails {
		if err := validateEmail(email); err == nil {
			t.Errorf("%q must be rejected", email)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if err := validatePassword("supersecret", "supersecret"); err != nil {
		t.Errorf("valid password rejected: %v", err)
	}
	if err := validatePassword("short", "short"); err == nil {
		t.Error("short password must be rejected")
	}
	if err := validatePassword("supersecret", "other"); err == nil {
		t.Error("mismatched passwords must be rejected")
	}
	if err := validatePassword(strings.Repeat("a", 100), strings.Repeat("a", 100)); err == nil {
		t.Error("password longer than bcrypt limit must be rejected")
	}
}

func TestNormalize(t *testing.T) {
	if got := normalizeEmail("  User@ACME.com "); got != "user@acme.com" {
		t.Errorf("unexpected email: %q", got)
	}
	if got := normalizeCurrency(" kzt "); got != "KZT" {
		t.Errorf("unexpected currency: %q", got)
	}
}

func TestValidateName(t *testing.T) {
	if _, err := validateName("  Roman  ", "name"); err != nil {
		t.Errorf("valid name rejected: %v", err)
	}
	if _, err := validateName("   ", "name"); err == nil {
		t.Error("blank name must be rejected")
	}
	if _, err := validateName(strings.Repeat("a", 300), "name"); err == nil {
		t.Error("too long name must be rejected")
	}
}
