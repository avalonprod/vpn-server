package vpn

import (
	"strings"

	remapi "github.com/Jolymmiles/remnawave-api-go/v2/api"
)

// Соответствие клиента формату подписки. Панель различает клиентов по
// User-Agent; повторяем это, потому что отдаём подписку от своего имени.
//
// Список зашит в код намеренно: он относится к протоколу общения с панелью и
// меняется вместе с версией SDK, а не по решению администратора. Подмешивать
// сюда данные из базы значило бы позволить сломать выдачу подписки правкой
// документа.
var clientFormats = []struct {
	marker string
	client remapi.SubscriptionGetSubscriptionByClientTypeClientType
}{
	{"clash-verge", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeMihomo},
	{"clash-meta", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeMihomo},
	{"clashmeta", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeMihomo},
	{"mihomo", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeMihomo},
	{"flclash", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeMihomo},
	{"clash", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeClash},
	{"stash", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeStash},
	{"sing-box", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"singbox", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"karing", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"nekobox", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"nekoray", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"throne", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"hiddify", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox},
	{"v2raytun", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeJSON},
	{"happ", remapi.SubscriptionGetSubscriptionByClientTypeClientTypeJSON},
}

// clientTypeFor выбирает формат по User-Agent. Второе значение — нужен ли
// специальный формат: для V2RayNG, Shadowrocket и прочих подходит базовый
// base64-список, который отдаёт обычная ручка подписки.
func clientTypeFor(userAgent string) (remapi.SubscriptionGetSubscriptionByClientTypeClientType, bool) {
	ua := strings.ToLower(userAgent)

	for _, format := range clientFormats {
		if strings.Contains(ua, format.marker) {
			return format.client, true
		}
	}
	return "", false
}

func contentTypeFor(client remapi.SubscriptionGetSubscriptionByClientTypeClientType) string {
	switch client {
	case remapi.SubscriptionGetSubscriptionByClientTypeClientTypeJSON:
		return "application/json; charset=utf-8"
	case remapi.SubscriptionGetSubscriptionByClientTypeClientTypeSingbox:
		return "application/json; charset=utf-8"
	default:
		// Clash, Mihomo и Stash работают с YAML.
		return "text/yaml; charset=utf-8"
	}
}
