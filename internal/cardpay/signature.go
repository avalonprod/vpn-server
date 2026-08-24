package cardpay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (r *Remote) VerifySignature(body []byte, signatures ...string) error {
	return verifySignature(r.secret, body, signatures...)
}

func verifySignature(secret string, body []byte, signatures ...string) error {
	if len(body) > MaxNotifyBytes {
		return fmt.Errorf("cardpay: notification is %d bytes, the limit is %d", len(body), MaxNotifyBytes)
	}

	expected := []byte(Sign(secret, body))
	matched := false
	present := false

	for _, signature := range signatures {
		signature = strings.TrimSpace(signature)
		if signature == "" {
			continue
		}
		present = true
		if hmac.Equal([]byte(signature), expected) {
			matched = true
		}
	}

	if !present {
		return fmt.Errorf("cardpay: notification has no signature header: %w", ErrBadSignature)
	}
	if !matched {
		return fmt.Errorf("cardpay: %w", ErrBadSignature)
	}
	return nil
}
