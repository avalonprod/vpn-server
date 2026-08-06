package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/vpn"
)

// panelStub — сервер, отвечающий как панель. Позволяет проверить клиент против
// разных форм ответа, не имея настоящего Remnawave.
type panelStub struct {
	*httptest.Server
	requests atomic.Int64
	handler  func(w http.ResponseWriter, r *http.Request)
	lastAuth string
	lastBody string
}

func newPanelStub(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *panelStub {
	t.Helper()

	stub := &panelStub{handler: handler}
	stub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stub.requests.Add(1)
		stub.lastAuth = r.Header.Get("Authorization")

		if r.Body != nil {
			body := make([]byte, 4096)
			n, _ := r.Body.Read(body)
			stub.lastBody = string(body[:n])
		}
		stub.handler(w, r)
	}))
	t.Cleanup(stub.Close)
	return stub
}

func newProvider(t *testing.T, stub *panelStub) *vpn.Remnawave {
	t.Helper()

	provider, err := vpn.New(vpn.Config{
		BaseURL: stub.URL,
		Token:   "panel-token",
		Timeout: 3 * time.Second,
		Retries: 2,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	return provider
}

func writeJSON(w http.ResponseWriter, status int, payload string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(payload))
}

func TestVPNSendsBearerToken(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{"response":{"inbounds":[]}}`)
	})

	if _, err := newProvider(t, stub).ListInbounds(context.Background()); err != nil {
		t.Fatalf("list inbounds: %v", err)
	}
	if stub.lastAuth != "Bearer panel-token" {
		t.Fatalf("неверный заголовок авторизации: %q", stub.lastAuth)
	}
}

// Главная причина отказа от SDK: панель другой версии присылает поля, которых
// в спецификации нет, и не присылает те, что там есть. Разбор должен брать
// нужное и не спотыкаться об остальное.
func TestVPNToleratesUnknownAndMissingFields(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{
			"response": {"inbounds": [
				{"uuid":"i-1","tag":"VLESS_PL","type":"vless","port":443,
				 "somethingNew":{"nested":true},"security":null},
				{"uuid":"i-2","tag":"VLESS_KZ"}
			]},
			"meta": {"version": "2.4.1"}
		}`)
	})

	inbounds, err := newProvider(t, stub).ListInbounds(context.Background())
	if err != nil {
		t.Fatalf("list inbounds: %v", err)
	}
	if len(inbounds) != 2 {
		t.Fatalf("ожидали 2 инбаунда, получили %d", len(inbounds))
	}
	if inbounds[0].Tag != "VLESS_PL" || inbounds[0].Port != 443 {
		t.Fatalf("неверно разобран инбаунд: %+v", inbounds[0])
	}
	// У второго нет ни типа, ни порта — это не повод падать.
	if inbounds[1].Tag != "VLESS_KZ" {
		t.Fatalf("неверно разобран инбаунд без необязательных полей: %+v", inbounds[1])
	}
}

// Счётчики и лимиты у разных версий приходят то числом, то строкой, то дробью.
func TestVPNAcceptsNumbersInAnyShape(t *testing.T) {
	cases := []struct {
		name string
		used string
		want int64
	}{
		{"целое число", `123456`, 123456},
		{"строка", `"123456"`, 123456},
		{"дробное", `123456.0`, 123456},
		{"null", `null`, 0},
		{"экспонента", `1.23456e5`, 123456},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, `{"response":{"uuid":"u-1","status":"ACTIVE",
					"userTraffic":{"usedTrafficBytes":`+c.used+`}}}`)
			})

			usage, err := newProvider(t, stub).GetUsage(context.Background(), "u-1")
			if err != nil {
				t.Fatalf("get usage: %v", err)
			}
			if usage.CounterBytes != c.want {
				t.Fatalf("ожидали %d, получили %d", c.want, usage.CounterBytes)
			}
		})
	}
}

func TestVPNMapsNotFound(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		// Форма ошибки без statusCode — та самая, на которой ломался SDK.
		writeJSON(w, 404, `{"message":"User not found","error":"Not Found"}`)
	})

	_, err := newProvider(t, stub).GetUsage(context.Background(), "u-1")
	if !errors.Is(err, vpn.ErrNotFound) {
		t.Fatalf("404 должен превращаться в ErrNotFound, получили: %v", err)
	}
}

func TestVPNSurfacesPanelMessage(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 400, `{"message":"inbounds must not be empty","error":"Bad Request"}`)
	})

	_, err := newProvider(t, stub).EnsureSquad(context.Background(), "org-acme", nil)
	if err == nil {
		t.Fatal("ошибка панели должна возвращаться наружу")
	}
	if !strings.Contains(err.Error(), "inbounds must not be empty") {
		t.Fatalf("сообщение панели потерялось: %v", err)
	}
	if !strings.Contains(err.Error(), "400") {
		t.Fatalf("код ответа потерялся: %v", err)
	}
}

// Ошибка 4xx сама не исправится: повторять её значит впустую задерживать сверку.
func TestVPNDoesNotRetryClientErrors(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 400, `{"message":"bad"}`)
	})

	_, _ = newProvider(t, stub).EnsureSquad(context.Background(), "org-acme", nil)
	if got := stub.requests.Load(); got != 1 {
		t.Fatalf("4xx не должна повторяться, запросов: %d", got)
	}
}

// Отказ сервера временный: сверка обязана его пережить и повторить.
func TestVPNRetriesServerErrors(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 503, `{"message":"service unavailable"}`)
	})

	_, err := newProvider(t, stub).ListInbounds(context.Background())
	if !errors.Is(err, vpn.ErrUnavailable) {
		t.Fatalf("5xx должна быть временной ошибкой, получили: %v", err)
	}
	if got := stub.requests.Load(); got != 2 {
		t.Fatalf("ожидали 2 попытки (Retries=2), сделано: %d", got)
	}
}

// Повторный вызов с тем же состоянием не должен писать в панель.
func TestVPNEnsureUserIsIdempotent(t *testing.T) {
	expire := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)

	var writes atomic.Int64
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		writeJSON(w, 200, `{"response":{
			"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"ACTIVE",
			"trafficLimitBytes":0,"expireAt":"`+expire.Format(time.RFC3339)+`",
			"hwidDeviceLimit":3,
			"activeInternalSquads":[{"uuid":"sq-1"}]}}`)
	})

	user, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:    "acme-1",
		SquadUUIDs:  []string{"sq-1"},
		ExpiresAt:   expire,
		DeviceLimit: 3,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if user.UUID != "u-1" || user.ShortUUID != "s-1" {
		t.Fatalf("неверно разобран пользователь: %+v", user)
	}
	if writes.Load() != 0 {
		t.Fatalf("совпадающее состояние не должно вызывать запись, записей: %d", writes.Load())
	}
}

// Панель сама переводит исчерпавшего лимит в LIMITED. Возвращать его в ACTIVE
// не нужно — иначе сверка гоняла бы запросы по кругу.
func TestVPNLeavesLimitedUsersAlone(t *testing.T) {
	expire := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)

	var writes atomic.Int64
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		writeJSON(w, 200, `{"response":{
			"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"LIMITED",
			"trafficLimitBytes":0,"expireAt":"`+expire.Format(time.RFC3339)+`",
			"activeInternalSquads":[{"uuid":"sq-1"}]}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:   "acme-1",
		SquadUUIDs: []string{"sq-1"},
		ExpiresAt:  expire,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if writes.Load() != 0 {
		t.Fatalf("LIMITED не должен переписываться, записей: %d", writes.Load())
	}
}

// Выключенного пользователя, наоборот, надо включить.
func TestVPNEnablesDisabledUser(t *testing.T) {
	expire := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)

	var patched atomic.Bool
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patched.Store(true)
		}
		writeJSON(w, 200, `{"response":{
			"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"DISABLED",
			"trafficLimitBytes":0,"expireAt":"`+expire.Format(time.RFC3339)+`",
			"activeInternalSquads":[{"uuid":"sq-1"}]}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:   "acme-1",
		SquadUUIDs: []string{"sq-1"},
		ExpiresAt:  expire,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if !patched.Load() {
		t.Fatal("выключенного пользователя надо было включить")
	}
}

// Подписка запрашивается по короткому идентификатору, а формат выбирается
// по User-Agent.
func TestVPNSubscriptionUsesShortUUIDAndClientFormat(t *testing.T) {
	cases := []struct {
		userAgent string
		wantPath  string
	}{
		{"v2rayNG/1.8.5", "/api/sub/short-1"},
		{"Happ/1.0", "/api/sub/short-1/json"},
		{"sing-box 1.9", "/api/sub/short-1/singbox"},
		{"clash-verge/2.0", "/api/sub/short-1/mihomo"},
		{"Clash/1.0", "/api/sub/short-1/clash"},
		{"Stash/2.0", "/api/sub/short-1/stash"},
	}

	for _, c := range cases {
		t.Run(c.userAgent, func(t *testing.T) {
			var path string
			stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("vless://config"))
			})

			sub, err := newProvider(t, stub).GetSubscription(
				context.Background(), "short-1", c.userAgent)
			if err != nil {
				t.Fatalf("get subscription: %v", err)
			}
			if path != c.wantPath {
				t.Fatalf("ожидали путь %s, запрошен %s", c.wantPath, path)
			}
			if string(sub.Body) != "vless://config" {
				t.Fatalf("тело подписки потерялось: %q", sub.Body)
			}
		})
	}
}

// Конфликт при создании — не ошибка: объект успели создать параллельно.
func TestVPNTreatsConflictAsExisting(t *testing.T) {
	var squadCreated atomic.Bool

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			// Кто-то создал сквад между нашим чтением и записью.
			squadCreated.Store(true)
			writeJSON(w, 409, `{"message":"Squad already exists"}`)
		case strings.HasSuffix(r.URL.Path, "/config-profiles/inbounds"):
			writeJSON(w, 200, `{"response":{"inbounds":[{"uuid":"i-1","tag":"VLESS_PL"}]}}`)
		case squadCreated.Load():
			writeJSON(w, 200, `{"response":{"internalSquads":[
				{"uuid":"sq-1","name":"org-acme","inbounds":[{"uuid":"i-1"}]}]}}`)
		default:
			writeJSON(w, 200, `{"response":{"internalSquads":[]}}`)
		}
	})

	uuid, err := newProvider(t, stub).EnsureSquad(
		context.Background(), "org-acme", []string{"VLESS_PL"})
	if err != nil {
		t.Fatalf("ensure squad: %v", err)
	}
	if uuid != "sq-1" {
		t.Fatalf("после конфликта должен вернуться существующий сквад, получили %q", uuid)
	}
}

// Неизвестный тег — ошибка данных, а не повод молча выдать урезанный доступ.
func TestVPNRejectsUnknownInboundTag(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{"response":{"inbounds":[{"uuid":"i-1","tag":"VLESS_PL"}]}}`)
	})

	_, err := newProvider(t, stub).EnsureSquad(
		context.Background(), "org-acme", []string{"VLESS_PL", "VLESS_NOWHERE"})
	if err == nil {
		t.Fatal("неизвестный тег должен приводить к ошибке")
	}
	if !strings.Contains(err.Error(), "VLESS_NOWHERE") {
		t.Fatalf("ошибка должна называть проблемный тег: %v", err)
	}
}

// Запрос на создание должен уходить в той форме, которую ждёт панель.
func TestVPNSendsExpectedCreateUserPayload(t *testing.T) {
	expire := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 404, `{"message":"not found"}`)
			return
		}
		writeJSON(w, 201, `{"response":{"uuid":"u-1","shortUuid":"s-1"}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:     "acme-1",
		SquadUUIDs:   []string{"sq-1"},
		TrafficLimit: 1024,
		ExpiresAt:    expire,
		DeviceLimit:  3,
		Enabled:      true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}

	var sent map[string]any
	if err := json.Unmarshal([]byte(stub.lastBody), &sent); err != nil {
		t.Fatalf("тело запроса не разбирается: %v (%s)", err, stub.lastBody)
	}

	checks := map[string]any{
		"username":          "acme-1",
		"status":            "ACTIVE",
		"trafficLimitBytes": float64(1024),
		"expireAt":          "2030-01-02T03:04:05Z",
		"hwidDeviceLimit":   float64(3),
	}
	for key, want := range checks {
		if sent[key] != want {
			t.Errorf("поле %s: ожидали %v, отправлено %v", key, want, sent[key])
		}
	}

	squads, ok := sent["activeInternalSquads"].([]any)
	if !ok || len(squads) != 1 || squads[0] != "sq-1" {
		t.Errorf("сквады отправлены неверно: %v", sent["activeInternalSquads"])
	}
}

// Лимит устройств не задан — поле не должно уходить вовсе, иначе панель
// получит ноль вместо «не ограничивать».
func TestVPNOmitsUnsetDeviceLimit(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 404, `{"message":"not found"}`)
			return
		}
		writeJSON(w, 201, `{"response":{"uuid":"u-1","shortUuid":"s-1"}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:  "acme-1",
		ExpiresAt: time.Now().UTC(),
		Enabled:   true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if strings.Contains(stub.lastBody, "hwidDeviceLimit") {
		t.Fatalf("незаданный лимит устройств не должен отправляться: %s", stub.lastBody)
	}
}

// Удаление уже удалённого — желаемое состояние, а не ошибка.
func TestVPNDeleteIsIdempotent(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 404, `{"message":"User not found"}`)
	})

	if err := newProvider(t, stub).DeleteUser(context.Background(), "u-1"); err != nil {
		t.Fatalf("повторное удаление должно проходить молча: %v", err)
	}
}

// Отмена контекста должна останавливать повторы немедленно.
func TestVPNStopsOnContextCancel(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 503, `{"message":"unavailable"}`)
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := newProvider(t, stub).ListInbounds(ctx); err == nil {
		t.Fatal("при отменённом контексте вызов должен завершаться ошибкой")
	}
}
