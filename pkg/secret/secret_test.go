package secret

import "testing"

func TestTokenIsUniqueAndLong(t *testing.T) {
	first, err := Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	second, err := Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}

	if first == second {
		t.Fatal("tokens must not repeat")
	}
	if len(first) != tokenBytes*2 {
		t.Fatalf("unexpected token length: %d", len(first))
	}
}

func TestHashIsStableAndIrreversible(t *testing.T) {
	token, err := Token()
	if err != nil {
		t.Fatalf("token: %v", err)
	}

	if Hash(token) != Hash(token) {
		t.Fatal("hash must be stable")
	}
	if Hash(token) == token {
		t.Fatal("hash must differ from the token")
	}
	if Hash(token) == Hash(token+"x") {
		t.Fatal("different tokens must hash differently")
	}
}
