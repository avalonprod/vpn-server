package tests

import (
	"strings"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/pkg/jwt"
)

const testSecret = "test-secret-value-16"

func TestJWTIssueAndParse(t *testing.T) {
	manager := jwt.New(testSecret, time.Hour)
	issuedAt := time.Now().UTC()

	signed, expiresAt, err := manager.Issue("admin-id", "org-id", issuedAt)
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
	if claims.Subject != "admin-id" || claims.OrganizationID != "org-id" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestJWTRejectsForeignSignature(t *testing.T) {
	signed, _, err := jwt.New(testSecret, time.Hour).Issue("admin-id", "org-id", time.Now().UTC())
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	if _, err := jwt.New("another-secret-value", time.Hour).Parse(signed); err == nil {
		t.Fatal("token signed with another secret must be rejected")
	}
}

func TestJWTRejectsExpired(t *testing.T) {
	manager := jwt.New(testSecret, time.Hour)

	signed, _, err := manager.Issue("admin-id", "org-id", time.Now().UTC().Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := manager.Parse(signed); err == nil {
		t.Fatal("expired token must be rejected")
	}
}

func TestJWTRejectsGarbage(t *testing.T) {
	manager := jwt.New(testSecret, time.Hour)

	for _, raw := range []string{"", "abc", strings.Repeat("a.", 3)} {
		if _, err := manager.Parse(raw); err == nil {
			t.Errorf("%q must be rejected", raw)
		}
	}
}

func TestJWTRejectsNoneAlgorithm(t *testing.T) {
	unsigned := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJhZG1pbi1pZCJ9."

	if _, err := jwt.New(testSecret, time.Hour).Parse(unsigned); err == nil {
		t.Fatal("alg=none token must be rejected")
	}
}
