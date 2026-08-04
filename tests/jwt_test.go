package tests

import (
	"strings"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/pkg/jwt"
)

const testSecret = "test-secret-value-16"

func manager(t *testing.T, key string) *jwt.Manager {
	t.Helper()

	m, err := jwt.NewManager(key)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	return m
}

func TestJWTIssueAndParse(t *testing.T) {
	signed, err := manager(t, testSecret).NewJWT("admin-id", time.Hour)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	subject, err := manager(t, testSecret).Parse(signed)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if subject != "admin-id" {
		t.Fatalf("unexpected subject: %q", subject)
	}
}

func TestJWTRejectsWeakKey(t *testing.T) {
	if _, err := jwt.NewManager(""); err == nil {
		t.Error("empty signing key must be rejected")
	}
	if _, err := jwt.NewManager("short"); err == nil {
		t.Error("short signing key must be rejected")
	}
}

func TestJWTRejectsForeignSignature(t *testing.T) {
	signed, err := manager(t, testSecret).NewJWT("admin-id", time.Hour)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	if _, err := manager(t, "another-secret-value").Parse(signed); err == nil {
		t.Fatal("token signed with another secret must be rejected")
	}
}

func TestRefreshTokenIsUnpredictable(t *testing.T) {
	m := manager(t, testSecret)

	first, err := m.NewRefreshToken()
	if err != nil {
		t.Fatalf("refresh token: %v", err)
	}
	second, err := m.NewRefreshToken()
	if err != nil {
		t.Fatalf("refresh token: %v", err)
	}

	if first == second {
		t.Fatal("refresh tokens issued in a row must differ")
	}
	if len(first) != 64 {
		t.Fatalf("unexpected refresh token length: %d", len(first))
	}
}

func TestJWTRejectsExpired(t *testing.T) {
	m := manager(t, testSecret)

	signed, err := m.NewJWT("admin-id", -time.Hour)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := m.Parse(signed); err == nil {
		t.Fatal("expired token must be rejected")
	}
}

func TestJWTRejectsGarbage(t *testing.T) {
	m := manager(t, testSecret)

	for _, raw := range []string{"", "abc", strings.Repeat("a.", 3)} {
		if _, err := m.Parse(raw); err == nil {
			t.Errorf("%q must be rejected", raw)
		}
	}
}

func TestJWTRejectsNoneAlgorithm(t *testing.T) {
	unsigned := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJhZG1pbi1pZCJ9."

	if _, err := manager(t, testSecret).Parse(unsigned); err == nil {
		t.Fatal("alg=none token must be rejected")
	}
}
