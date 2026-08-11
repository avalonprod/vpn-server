package cryptopay

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const MaxIPNBytes = 64 << 10

func (r *Remote) VerifySignature(body []byte, signature string) error {
	return verifySignature(r.ipnSecret, body, signature)
}

func verifySignature(secret string, body []byte, signature string) error {
	if secret == "" {
		return fmt.Errorf("%w: ipn secret is not set", ErrBadSignature)
	}

	want, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(want) != sha512.Size {
		return ErrBadSignature
	}

	for _, arraysAsObjects := range []bool{false, true} {
		canonical, err := canonicalJSON(body, arraysAsObjects)
		if err != nil {
			return err
		}

		mac := hmac.New(sha512.New, []byte(secret))
		mac.Write(canonical)
		if hmac.Equal(mac.Sum(nil), want) {
			return nil
		}
	}
	return ErrBadSignature
}

func Sign(secret string, body []byte) (string, error) {
	canonical, err := canonicalJSON(body, false)
	if err != nil {
		return "", err
	}

	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(canonical)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func canonicalJSON(body []byte, arraysAsObjects bool) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()

	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("cryptopay: ipn body is not json: %w", err)
	}
	if decoder.More() {
		return nil, fmt.Errorf("cryptopay: ipn body has trailing data")
	}

	var out bytes.Buffer
	if err := writeCanonical(&out, parsed, arraysAsObjects); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeCanonical(out *bytes.Buffer, value any, arraysAsObjects bool) error {
	switch typed := value.(type) {
	case map[string]any:
		return writeObject(out, typed, arraysAsObjects)
	case []any:
		if arraysAsObjects {
			return writeObject(out, indexed(typed), true)
		}
		return writeArray(out, typed, arraysAsObjects)
	default:
		return writeScalar(out, value)
	}
}

func writeObject(out *bytes.Buffer, fields map[string]any, arraysAsObjects bool) error {
	out.WriteByte('{')

	for i, key := range propertyOrder(fields) {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := writeScalar(out, key); err != nil {
			return err
		}
		out.WriteByte(':')
		if err := writeCanonical(out, fields[key], arraysAsObjects); err != nil {
			return err
		}
	}

	out.WriteByte('}')
	return nil
}

func writeArray(out *bytes.Buffer, items []any, arraysAsObjects bool) error {
	out.WriteByte('[')

	for i, item := range items {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := writeCanonical(out, item, arraysAsObjects); err != nil {
			return err
		}
	}

	out.WriteByte(']')
	return nil
}

func writeScalar(out *bytes.Buffer, value any) error {
	var scratch bytes.Buffer

	encoder := json.NewEncoder(&scratch)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("cryptopay: canonical json: %w", err)
	}

	out.Write(bytes.TrimRight(scratch.Bytes(), "\n"))
	return nil
}

func indexed(items []any) map[string]any {
	fields := make(map[string]any, len(items))
	for i, item := range items {
		fields[strconv.Itoa(i)] = item
	}
	return fields
}

func propertyOrder(fields map[string]any) []string {
	var indexes, names []string
	for key := range fields {
		if isArrayIndex(key) {
			indexes = append(indexes, key)
		} else {
			names = append(names, key)
		}
	}

	sort.Slice(indexes, func(i, j int) bool {
		if len(indexes[i]) != len(indexes[j]) {
			return len(indexes[i]) < len(indexes[j])
		}
		return indexes[i] < indexes[j]
	})
	sort.Strings(names)

	return append(indexes, names...)
}

func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	for i := range len(key) {
		if key[i] < '0' || key[i] > '9' {
			return false
		}
	}

	value, err := strconv.ParseUint(key, 10, 64)
	return err == nil && value < 1<<32-1
}
