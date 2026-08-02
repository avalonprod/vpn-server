package jwt

import (
	"strings"
	"testing"
	"time"
)

func TestIssueAndParse(t *testing.T) {
	manager := New("test-secret-value-16", time.Hour)
	issuedAt := time.Now().UTC()

	signed, expiresAt, err := manager.Issue("admin-id", "org-id", "owner", issuedAt)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if !expiresAt.After(issuedAt) {
		t.Fatal("expiration must be in the future")
	}

	claims, err := manager.Parse(signed)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.Subject != "admin-id" || claims.OrganizationID != "org-id" || claims.Role != "owner" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestParseRejectsForeignSignature(t *testing.T) {
	signed, _, err := New("test-secret-value-16", time.Hour).Issue("admin-id", "org-id", "owner", time.Now().UTC())
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	if _, err := New("another-secret-value", time.Hour).Parse(signed); err == nil {
		t.Fatal("token signed with another secret must be rejected")
	}
}

func TestParseRejectsExpired(t *testing.T) {
	manager := New("test-secret-value-16", time.Hour)

	signed, _, err := manager.Issue("admin-id", "org-id", "owner", time.Now().UTC().Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := manager.Parse(signed); err == nil {
		t.Fatal("expired token must be rejected")
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	manager := New("test-secret-value-16", time.Hour)

	for _, raw := range []string{"", "abc", strings.Repeat("a.", 3)} {
		if _, err := manager.Parse(raw); err == nil {
			t.Errorf("%q must be rejected", raw)
		}
	}
}

func TestParseRejectsNoneAlgorithm(t *testing.T) {
	manager := New("test-secret-value-16", time.Hour)

	unsigned := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJhZG1pbi1pZCJ9."
	if _, err := manager.Parse(unsigned); err == nil {
		t.Fatal("alg=none token must be rejected")
	}
}
