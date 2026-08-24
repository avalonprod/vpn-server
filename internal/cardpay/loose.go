package cardpay

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

type looseString string

func (l *looseString) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*l = ""
		return nil
	}
	if data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*l = looseString(text)
		return nil
	}
	*l = looseString(strings.Trim(string(data), `"`))
	return nil
}

type looseInt int64

func (l *looseInt) UnmarshalJSON(data []byte) error {
	var text looseString
	if err := text.UnmarshalJSON(data); err != nil {
		return err
	}

	value, err := strconv.ParseFloat(strings.TrimSpace(string(text)), 64)
	if err != nil {
		*l = 0
		return nil
	}
	*l = looseInt(value)
	return nil
}

type looseBool bool

func (l *looseBool) UnmarshalJSON(data []byte) error {
	var text looseString
	if err := text.UnmarshalJSON(data); err != nil {
		return err
	}

	*l = looseBool(truthy(string(text)))
	return nil
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}
