package secret

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
)

const tokenBytes = 32

func Token() (string, error) {
	buf := make([]byte, tokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("secret: generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

const maxDigits = 9

func Code(digits int) (string, error) {
	if digits < 1 || digits > maxDigits {
		return "", fmt.Errorf("secret: code length %d is out of range", digits)
	}

	bound := big.NewInt(1)
	for range digits {
		bound.Mul(bound, big.NewInt(10))
	}

	value, err := rand.Int(rand.Reader, bound)
	if err != nil {
		return "", fmt.Errorf("secret: generate code: %w", err)
	}
	return fmt.Sprintf("%0*d", digits, value), nil
}

func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
