package vpn

import "strings"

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

func clientFormatFor(userAgent string) (string, bool) {
	ua := strings.ToLower(userAgent)

	for _, entry := range clientFormats {
		if strings.Contains(ua, entry.marker) {
			return entry.format, true
		}
	}
	return "", false
}
