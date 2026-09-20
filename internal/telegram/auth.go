package telegram

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const InitDataTTL = 5 * time.Minute

var ErrInitData = errors.New("telegram: invalid init data")

type Identity struct {
	ID    int64 `json:"id"`
	IsBot bool  `json:"is_bot"`
}

func ValidateInitData(raw, token string, now time.Time) (Identity, string, error) {
	invalid := func() (Identity, string, error) { return Identity{}, "", ErrInitData }
	if token == "" || len(raw) == 0 || len(raw) > 16384 {
		return invalid()
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return invalid()
	}
	lines := make([]string, 0, len(values))
	for key, entries := range values {
		if len(entries) != 1 || key == "" || strings.ContainsAny(key, "\r\n=") || strings.ContainsAny(entries[0], "\r\n") {
			return invalid()
		}
		if key != "hash" {
			lines = append(lines, key+"="+entries[0])
		}
	}
	signature, err := hex.DecodeString(values.Get("hash"))
	if err != nil || len(signature) != sha256.Size {
		return invalid()
	}
	sort.Strings(lines)
	secret := hmac.New(sha256.New, []byte("WebAppData"))
	secret.Write([]byte(token))
	mac := hmac.New(sha256.New, secret.Sum(nil))
	mac.Write([]byte(strings.Join(lines, "\n")))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return invalid()
	}
	seconds, err := strconv.ParseInt(values.Get("auth_date"), 10, 64)
	if err != nil || seconds <= 0 {
		return invalid()
	}
	issued := time.Unix(seconds, 0)
	if issued.After(now.Add(30*time.Second)) || !issued.Add(InitDataTTL).After(now) {
		return invalid()
	}
	var identity Identity
	if json.Unmarshal([]byte(values.Get("user")), &identity) != nil || identity.ID <= 0 || identity.ID > 1<<52 || identity.IsBot {
		return invalid()
	}
	return identity, hex.EncodeToString(signature), nil
}
