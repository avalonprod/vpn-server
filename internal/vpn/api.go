package vpn

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Типы ответов панели. Описаны только те поля, которые нам действительно
// нужны: всё остальное игнорируется. Это главное отличие от генерации по
// спецификации — панель может добавлять и убирать поля, менять формат ошибок
// и версию, а интеграция продолжает работать, пока на месте нужные нам поля.

// Ответы панели завёрнуты в общий конверт {"response": ...}.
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
	ShortUUID         string         `json:"shortUuid"`
	Username          string         `json:"username"`
	Status            string         `json:"status"`
	TrafficLimitBytes flexInt        `json:"trafficLimitBytes"`
	ExpireAt          flexTime       `json:"expireAt"`
	HwidDeviceLimit   flexInt        `json:"hwidDeviceLimit"`
	Squads            []squadRefDTO  `json:"activeInternalSquads"`
	Traffic           userTrafficDTO `json:"userTraffic"`
}

// createUserReq и updateUserReq различаются одним: при обновлении обязателен
// uuid, а username менять нельзя. Держим их раздельно, чтобы случайно не
// отправить панели поле, которого она в этом запросе не ждёт.
type createUserReq struct {
	Username     string   `json:"username"`
	Status       string   `json:"status"`
	TrafficLimit int64    `json:"trafficLimitBytes"`
	ExpireAt     string   `json:"expireAt"`
	DeviceLimit  *int     `json:"hwidDeviceLimit,omitempty"`
	Squads       []string `json:"activeInternalSquads"`
}

type updateUserReq struct {
	UUID         string   `json:"uuid"`
	Status       string   `json:"status"`
	TrafficLimit int64    `json:"trafficLimitBytes"`
	ExpireAt     string   `json:"expireAt"`
	DeviceLimit  *int     `json:"hwidDeviceLimit,omitempty"`
	Squads       []string `json:"activeInternalSquads"`
}

type createSquadReq struct {
	Name     string   `json:"name"`
	Inbounds []string `json:"inbounds"`
}

type updateSquadReq struct {
	UUID     string   `json:"uuid"`
	Inbounds []string `json:"inbounds"`
}

// Статусы пользователя в панели. LIMITED и EXPIRED панель выставляет сама,
// когда исчерпан лимит или истёк срок, — возвращать такого в ACTIVE не нужно.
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

// flexInt читает число, даже если панель прислала его строкой, дробным или
// null. Разные версии Remnawave отдают счётчики то числом, то строкой —
// строгий int64 на этом ломается, а нам важно только значение.
type flexInt int64

func (f *flexInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}

	// Строку разворачиваем и разбираем как число.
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

// flexTime принимает время в нескольких раскладках: панель отдаёт RFC 3339,
// но с миллисекундами и без, с Z и со смещением. Пустое значение и null
// означают «не задано».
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

// Панель принимает время в RFC 3339. Отдаём его же, без наносекунд:
// лишняя точность ничего не меняет, а читаемость логов портит.
func formatTime(value time.Time) string {
	return value.UTC().Truncate(time.Second).Format(time.RFC3339)
}
