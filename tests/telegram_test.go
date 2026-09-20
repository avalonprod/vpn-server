package tests

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/config"
	"github.com/spaceszone/vpn-server/internal/leadnotify"
	"github.com/spaceszone/vpn-server/internal/telegram"
)

const telegramTestToken = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijk"

func signedTelegramData(token string, values url.Values) string {
	lines := make([]string, 0, len(values))
	for key := range values {
		if key != "hash" {
			lines = append(lines, key+"="+values.Get(key))
		}
	}
	sort.Strings(lines)
	key := hmac.New(sha256.New, []byte("WebAppData"))
	key.Write([]byte(token))
	mac := hmac.New(sha256.New, key.Sum(nil))
	mac.Write([]byte(strings.Join(lines, "\n")))
	values.Set("hash", hex.EncodeToString(mac.Sum(nil)))
	return values.Encode()
}

func telegramData(id int64, now time.Time, query string) string {
	return signedTelegramData(telegramTestToken, url.Values{
		"user":      {fmt.Sprintf(`{"id":%d,"first_name":"Роман","username":"operator"}`, id)},
		"auth_date": {strconv.FormatInt(now.Unix(), 10)}, "query_id": {query}, "signature": {"telegram-ed25519-signature"},
	})
}

func TestTelegramInitDataAuthenticityAndFreshness(t *testing.T) {
	now := time.Unix(1800000000, 0)
	valid := telegramData(1234567890123, now, "query")
	identity, fingerprint, err := telegram.ValidateInitData(valid, telegramTestToken, now)
	if err != nil || identity.ID != 1234567890123 || len(fingerprint) != 64 {
		t.Fatalf("valid Telegram identity rejected: %v %v", identity, err)
	}
	cases := map[string]string{
		"expired":            telegramData(1, now.Add(-5*time.Minute), "query"),
		"future":             telegramData(1, now.Add(31*time.Second), "query"),
		"duplicate user":     valid + "&user=%7B%22id%22%3A1%7D",
		"duplicate hash":     valid + "&hash=00",
		"duplicate date":     valid + "&auth_date=1800000000",
		"malformed encoding": valid + "&bad=%XX",
		"oversized":          strings.Repeat("a", 16385),
		"wrong bot":          signedTelegramData("other-bot", url.Values{"user": {`{"id":1}`}, "auth_date": {"1800000000"}}),
		"negative ID":        telegramData(-1, now, "query"),
		"zero ID":            telegramData(0, now, "query"),
		"missing signature":  "user=%7B%22id%22%3A1%7D&auth_date=1800000000",
	}
	values, _ := url.ParseQuery(valid)
	values.Set("user", `{"id":99}`)
	cases["forged identity"] = values.Encode()
	values, _ = url.ParseQuery(valid)
	values.Set("signature", "changed")
	cases["tampered signature field"] = values.Encode()
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := telegram.ValidateInitData(raw, telegramTestToken, now); err == nil {
				t.Fatal("unsafe initData accepted")
			}
		})
	}
	for name, userJSON := range map[string]string{"bot": `{"id":1,"is_bot":true}`, "string ID": `{"id":"1"}`, "float ID": `{"id":1.5}`, "missing user": `{}`, "null": "null"} {
		t.Run(name, func(t *testing.T) {
			raw := signedTelegramData(telegramTestToken, url.Values{"user": {userJSON}, "auth_date": {"1800000000"}})
			if _, _, err := telegram.ValidateInitData(raw, telegramTestToken, now); err == nil {
				t.Fatal("invalid identity accepted")
			}
		})
	}
	if _, _, err := telegram.ValidateInitData(valid, "", now); err == nil {
		t.Fatal("empty token accepted")
	}
}

type telegramTransport func(*http.Request) (*http.Response, error)

func (f telegramTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTelegramSendProtectsContentAndHandlesFailures(t *testing.T) {
	client := telegram.NewClient(telegramTestToken, telegramTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.telegram.org" || r.URL.Scheme != "https" || r.Method != "POST" {
			t.Fatal("unexpected Telegram destination")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["chat_id"] != float64(123) || body["protect_content"] != true || body["parse_mode"] != nil || body["link_preview_options"].(map[string]any)["is_disabled"] != true {
			t.Fatalf("unsafe message: %v", body)
		}
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":429,"description":"sensitive data","parameters":{"retry_after":120}}`)), Header: make(http.Header)}, nil
	}))
	err := client.Send(context.Background(), 123, "<b>untrusted name</b>")
	var failure *telegram.SendError
	if !errors.As(err, &failure) || failure.Code != 429 || failure.RetryAfter != 120*time.Second {
		t.Fatalf("rate limit ignored: %v", err)
	}
	if strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), telegramTestToken) {
		t.Fatal("Telegram response leaked")
	}
	client = telegram.NewClient(telegramTestToken, telegramTransport(func(r *http.Request) (*http.Response, error) { return nil, fmt.Errorf("request failed: %s", r.URL) }))
	if err := client.Send(context.Background(), 123, "lead"); err == nil || strings.Contains(err.Error(), telegramTestToken) {
		t.Fatalf("token leaked in transport error: %v", err)
	}
	if err := client.Send(context.Background(), -100, "lead"); err == nil {
		t.Fatal("group delivery accepted")
	}
}

func TestTelegramLeadMessageIsBoundedAndHonest(t *testing.T) {
	long := strings.Repeat("🚀", 300)
	lead := &admin.Organization{
		ID:           "lead-id",
		Name:         long,
		CreatedAt:    time.Now(),
		AccessActive: true,
		Owner: &admin.LeadOwner{
			Name:                long,
			Email:               long,
			Contact:             long,
			EmailVerified:       true,
			Provisioned:         true,
			TrafficObserved:     true,
			VPNConnectionStatus: "connected-marker",
		},
		Subscription: &admin.LeadSubscription{PlanID: "plan-marker", PlanName: "Plan marker", Status: "subscription-marker"},
		UTM:          admin.UTM{Source: long, Medium: long, Campaign: long, Term: long, Content: long},
	}
	message := leadnotify.FormatLead(lead)
	if len(utf16.Encode([]rune(message))) > 4096 {
		t.Fatal("message exceeds Telegram limit")
	}
	for _, section := range []string{"🆕 Новый лид", "👤 Контакт", "🏢 Организация", "📣 Источник", "🆔 ID организации: lead-id"} {
		if !strings.Contains(message, section) {
			t.Fatalf("missing message section %q: %s", section, message)
		}
	}
	for _, excluded := range []string{"Почта подтверждена", "VPN-доступ создан", "Доступ организации активен", "Подключение", "Подписка", "Тариф", "connected-marker", "plan-marker", "Plan marker", "subscription-marker"} {
		if strings.Contains(message, excluded) {
			t.Fatalf("registration-time message contains %q: %s", excluded, message)
		}
	}
	lead.Owner.Name = "test\nНовый лид\u202e"
	message = leadnotify.FormatLead(lead)
	if strings.Contains(message, "test\n") || strings.Contains(message, "\u202e") {
		t.Fatal("untrusted control characters retained")
	}
}

func TestTelegramLeadMessageHandlesMissingUTM(t *testing.T) {
	message := leadnotify.FormatLead(&admin.Organization{ID: "lead-id", CreatedAt: time.Date(2026, 9, 20, 12, 34, 0, 0, time.UTC)})
	if !strings.Contains(message, "• UTM-метки не указаны") || !strings.Contains(message, "• Регистрация: 20.09.2026, 12:34 UTC") {
		t.Fatalf("missing UTM or readable registration time: %s", message)
	}
}

func TestTelegramPlanRequestMessageIsBoundedAndSafe(t *testing.T) {
	long := strings.Repeat("🚀", 300)
	request := &billing.PlanRequest{
		ID:               "request-id",
		OrganizationID:   "organization-id",
		OrganizationName: long,
		TeamSize:         45,
		Requester:        billing.Requester{Name: long, Email: long, Contact: long},
		CreatedAt:        time.Date(2026, 9, 20, 12, 34, 0, 0, time.UTC),
	}
	message := leadnotify.FormatPlanRequest(request)
	if len(utf16.Encode([]rune(message))) > 4096 {
		t.Fatal("message exceeds Telegram limit")
	}
	for _, value := range []string{"📋 Запрос нового тарифа", "👤 Контакт", "🏢 Организация", "• Размер команды: 45", "• Запрос создан: 20.09.2026, 12:34 UTC", "🆔 ID заявки: request-id", "🆔 ID организации: organization-id"} {
		if !strings.Contains(message, value) {
			t.Fatalf("missing message value %q: %s", value, message)
		}
	}
	request.Requester.Name = "test\nНовый тариф\u202e"
	message = leadnotify.FormatPlanRequest(request)
	if strings.Contains(message, "test\n") || strings.Contains(message, "\u202e") {
		t.Fatal("untrusted control characters retained")
	}
}

func TestTelegramConfigFailsClosed(t *testing.T) {
	for _, values := range []map[string]string{
		{"TELEGRAM_BOT_TOKEN": telegramTestToken},
		{"TELEGRAM_ADMIN_IDS": "123"},
		{"TELEGRAM_LEAD_NOTIFICATIONS": "true"},
		{"TELEGRAM_BOT_TOKEN": telegramTestToken, "TELEGRAM_ADMIN_IDS": "@owner"},
		{"TELEGRAM_BOT_TOKEN": telegramTestToken, "TELEGRAM_ADMIN_IDS": "-100"},
		{"TELEGRAM_BOT_TOKEN": "bad/token", "TELEGRAM_ADMIN_IDS": "123"},
	} {
		t.Run(fmt.Sprint(values), func(t *testing.T) {
			t.Setenv("JWT_SECRET", testSecret)
			t.Setenv("TELEGRAM_BOT_TOKEN", "")
			t.Setenv("TELEGRAM_ADMIN_IDS", "")
			t.Setenv("TELEGRAM_LEAD_NOTIFICATIONS", "false")
			for key, value := range values {
				t.Setenv(key, value)
			}
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "TELEGRAM_") {
				t.Fatalf("unsafe config accepted: %v", err)
			}
		})
	}
	t.Setenv("JWT_SECRET", testSecret)
	t.Setenv("TELEGRAM_BOT_TOKEN", telegramTestToken)
	t.Setenv("TELEGRAM_ADMIN_IDS", "123,123,456")
	t.Setenv("TELEGRAM_LEAD_NOTIFICATIONS", "true")
	cfg, err := config.Load()
	if err != nil || len(cfg.Telegram.AdminIDs) != 2 || !cfg.Telegram.Enabled() {
		t.Fatalf("valid config: %v %v", cfg, err)
	}
}

func TestTelegramProductionRequiresHTTPSAndExactOrigins(t *testing.T) {
	prepare := func(t *testing.T) {
		t.Helper()
		t.Setenv("APP_ENV", "production")
		t.Setenv("JWT_SECRET", "production-secret-that-is-at-least-32-characters")
		t.Setenv("TELEGRAM_BOT_TOKEN", telegramTestToken)
		t.Setenv("TELEGRAM_ADMIN_IDS", "123")
		t.Setenv("RATE_LIMIT_ENABLED", "true")
		t.Setenv("FRONTEND_URL", "https://app.example.com")
	}

	t.Run("https", func(t *testing.T) {
		prepare(t)
		t.Setenv("APP_PUBLIC_URL", "http://api.example.com")
		t.Setenv("CORS_ALLOWED_ORIGINS", "https://mini.example.com")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "APP_PUBLIC_URL must be https for Telegram") {
			t.Fatalf("HTTP accepted in production: %v", err)
		}
	})

	t.Run("wildcard origin", func(t *testing.T) {
		prepare(t)
		t.Setenv("APP_PUBLIC_URL", "https://api.example.com")
		t.Setenv("CORS_ALLOWED_ORIGINS", "*")
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "CORS_ALLOWED_ORIGINS must use explicit origins") {
			t.Fatalf("wildcard origin accepted in production: %v", err)
		}
	})
}
