package cardpay

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

const MinVaultSecret = 32

type Vault struct {
	aead cipher.AEAD
}

func NewVault(secret string) (*Vault, error) {
	if len(strings.TrimSpace(secret)) < MinVaultSecret {
		return nil, fmt.Errorf("cardpay: vault secret must be at least %d characters", MinVaultSecret)
	}

	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("cardpay: vault cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("cardpay: vault mode: %w", err)
	}
	return &Vault{aead: aead}, nil
}

func (v *Vault) Seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}

	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("cardpay: vault nonce: %w", err)
	}

	sealed := v.aead.Seal(nonce, nonce, []byte(plain), nil)
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

func (v *Vault) Open(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}

	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil {
		return "", fmt.Errorf("cardpay: vault decode: %w", err)
	}
	if len(raw) < v.aead.NonceSize() {
		return "", fmt.Errorf("cardpay: vault value is too short")
	}

	plain, err := v.aead.Open(nil, raw[:v.aead.NonceSize()], raw[v.aead.NonceSize():], nil)
	if err != nil {
		return "", fmt.Errorf("cardpay: vault open: %w", err)
	}
	return string(plain), nil
}
