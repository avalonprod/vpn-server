package vpn

import "strings"

// Соответствие клиента формату подписки. Панель различает клиентов по
// User-Agent; повторяем это, потому что отдаём подписку от своего имени.
//
// Список зашит в код намеренно: он относится к протоколу общения с панелью,
// а не к настройкам администратора. Подмешивать сюда данные из базы значило
// бы позволить сломать выдачу подписки правкой документа.
//
// Порядок важен: более частные метки идут раньше общих, иначе `clash` поймает
// и `clash-meta`, которому нужен другой формат.
var clientFormats = []struct {
	marker string
	format string
}{
	{"clash-verge", "mihomo"},
	{"clash-meta", "mihomo"},
	{"clashmeta", "mihomo"},
	{"mihomo", "mihomo"},
	{"flclash", "mihomo"},
	{"stash", "stash"},
	{"clash", "clash"},
	{"sing-box", "singbox"},
	{"singbox", "singbox"},
	{"karing", "singbox"},
	{"nekobox", "singbox"},
	{"nekoray", "singbox"},
	{"throne", "singbox"},
	{"hiddify", "singbox"},
	{"v2raytun", "json"},
	{"happ", "json"},
}

// clientFormatFor выбирает формат по User-Agent. Второе значение — нужен ли
// особый формат вообще: V2RayNG, Shadowrocket и прочим подходит базовый
// base64-список, который отдаёт обычная ручка подписки.
func clientFormatFor(userAgent string) (string, bool) {
	ua := strings.ToLower(userAgent)

	for _, entry := range clientFormats {
		if strings.Contains(ua, entry.marker) {
			return entry.format, true
		}
	}
	return "", false
}
