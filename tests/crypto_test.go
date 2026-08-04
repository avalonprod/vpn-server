package tests

import (
	"testing"

	"github.com/spaceszone/vpn-server/pkg/hasher"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := hasher.Hash("supersecret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if hash == "supersecret" {
		t.Fatal("password must not be stored as plain text")
	}
	if !hasher.Verify(hash, "supersecret") {
		t.Fatal("correct password must pass")
	}
	if hasher.Verify(hash, "wrong-password") {
		t.Fatal("wrong password must fail")
	}
	if hasher.Verify("", "supersecret") {
		t.Fatal("empty hash must never verify")
	}
}

func TestPasswordHashIsSalted(t *testing.T) {
	first, err := hasher.Hash("supersecret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	second, err := hasher.Hash("supersecret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if first == second {
		t.Fatal("hashes of the same password must differ")
	}
}

func TestSecretTokenIsUnique(t *testing.T) {
	first, err := secret.Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	second, err := secret.Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}

	if first == second {
		t.Fatal("tokens must not repeat")
	}
	if len(first) != 64 {
		t.Fatalf("unexpected token length: %d", len(first))
	}
}

func TestSecretHashIsStableAndIrreversible(t *testing.T) {
	token, err := secret.Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}

	if secret.Hash(token) != secret.Hash(token) {
		t.Fatal("hash must be stable")
	}
	if secret.Hash(token) == token {
		t.Fatal("hash must differ from the token")
	}
	if secret.Hash(token) == secret.Hash(token+"x") {
		t.Fatal("different tokens must hash differently")
	}
}
