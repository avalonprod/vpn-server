package vpn

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

type envelope[T any] struct {
	Response T `json:"response"`
}

type inboundDTO struct {
	UUID        string  `json:"uuid"`
	Tag         string  `json:"tag"`
	Type        string  `json:"type"`
	Port        flexInt `json:"port"`
	ProfileUUID string  `json:"profileUuid"`
}

type nodeDTO struct {
	UUID              string    `json:"uuid"`
	Name              string    `json:"name"`
	Address           string    `json:"address"`
	Port              flexInt   `json:"port"`
	CountryCode       string    `json:"countryCode"`
	IsDisabled        *flexBool `json:"isDisabled"`
	IsConnected       *flexBool `json:"isConnected"`
	IsXrayRunning     *flexBool `json:"isXrayRunning"`
	LastStatusMessage *string   `json:"lastStatusMessage"`
}

type inboundListDTO struct {
	Inbounds []inboundDTO `json:"inbounds"`
}

type squadDTO struct {
	UUID     string       `json:"uuid"`
	Name     string       `json:"name"`
	Inbounds []inboundDTO `json:"inbounds"`
}

type squadListDTO struct {
	InternalSquads []squadDTO `json:"internalSquads"`
}

type squadRefDTO struct {
	UUID string `json:"uuid"`
}

type userTrafficDTO struct {
	UsedTrafficBytes flexInt `json:"usedTrafficBytes"`
	OnlineAt         *string `json:"onlineAt"`
}

type userDTO struct {
	UUID              string         `json:"uuid"`
	ID                flexInt        `json:"id"`
	ShortUUID         string         `json:"shortUuid"`
	Username          string         `json:"username"`
	Status            string         `json:"status"`
	TrafficLimitBytes flexInt        `json:"trafficLimitBytes"`
	ExpireAt          flexTime       `json:"expireAt"`
	HwidDeviceLimit   flexInt        `json:"hwidDeviceLimit"`
	Squads            []squadRefDTO  `json:"activeInternalSquads"`
	Traffic           userTrafficDTO `json:"userTraffic"`
}

type userListDTO struct {
	Users []userDTO `json:"users"`
}

func (u *userDTO) key() string {
	if u.UUID != "" {
		return u.UUID
	}
	if id := u.ID.Int64(); id != 0 {
		return strconv.FormatInt(id, 10)
	}
	return ""
}

type createUserReq struct {
	Username     string   `json:"username"`
	Status       string   `json:"status"`
	TrafficLimit int64    `json:"trafficLimitBytes"`
	ExpireAt     string   `json:"expireAt"`
	DeviceLimit  *int     `json:"hwidDeviceLimit,omitempty"`
	Squads       []string `json:"activeInternalSquads"`
}

type updateUserReq struct {
	UUID         string   `json:"uuid,omitempty"`
	ID           int64    `json:"id,omitempty"`
	Status       string   `json:"status"`
	TrafficLimit int64    `json:"trafficLimitBytes"`
	ExpireAt     string   `json:"expireAt"`
	DeviceLimit  *int     `json:"hwidDeviceLimit,omitempty"`
	Squads       []string `json:"activeInternalSquads"`
}

const (
	statusActive   = "ACTIVE"
	statusDisabled = "DISABLED"
	statusLimited  = "LIMITED"
	statusExpired  = "EXPIRED"
)

func statusFor(enabled bool) string {
	if enabled {
		return statusActive
	}
	return statusDisabled
}

type flexInt int64

func (f *flexInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}

	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		if text == "" {
			*f = 0
			return nil
		}
		trimmed = []byte(text)
	}

	value, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil {
		return fmt.Errorf("vpn: expected a number, got %s", trimmed)
	}

	*f = flexInt(int64(value))
	return nil
}

func (f flexInt) Int64() int64 { return int64(f) }
func (f flexInt) Int() int     { return int(f) }

type flexBool bool

func (f *flexBool) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}

	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		trimmed = []byte(text)
	}

	switch string(trimmed) {
	case "true", "1", "yes", "on":
		*f = true
	case "false", "0", "no", "off", "":
		*f = false
	default:
		return fmt.Errorf("vpn: expected a boolean, got %s", trimmed)
	}
	return nil
}

func (f *flexBool) value() *bool {
	if f == nil {
		return nil
	}
	out := bool(*f)
	return &out
}

type flexTime struct{ time.Time }

var timeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.000Z",
	"2006-01-02T15:04:05",
	"2006-01-02",
}

func (f *flexTime) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		f.Time = time.Time{}
		return nil
	}

	var text string
	if err := json.Unmarshal(trimmed, &text); err != nil {
		return fmt.Errorf("vpn: expected a time string, got %s", trimmed)
	}
	if text == "" {
		f.Time = time.Time{}
		return nil
	}

	for _, layout := range timeLayouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			f.Time = parsed.UTC()
			return nil
		}
	}
	return fmt.Errorf("vpn: cannot parse time %q", text)
}

func formatTime(value time.Time) string {
	return value.UTC().Truncate(time.Second).Format(time.RFC3339)
}
