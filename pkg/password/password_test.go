package password

import "testing"

func TestHashAndVerify(t *testing.T) {
	hash, err := Hash("supersecret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if hash == "supersecret" {
		t.Fatal("password must not be stored as plain text")
	}
	if !Verify(hash, "supersecret") {
		t.Fatal("correct password must pass")
	}
	if Verify(hash, "wrong-password") {
		t.Fatal("wrong password must fail")
	}
}

func TestHashIsSalted(t *testing.T) {
	first, err := Hash("supersecret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	second, err := Hash("supersecret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if first == second {
		t.Fatal("hashes of the same password must differ")
	}
}

func TestVerifyEmptyHash(t *testing.T) {
	if Verify("", "supersecret") {
		t.Fatal("empty hash must never verify")
	}
}
