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
	if inbounds[1].Tag != "VLESS_KZ" {
		t.Fatalf("неверно разобран инбаунд без необязательных полей: %+v", inbounds[1])
	}
}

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

			usage, err := newProvider(t, stub).GetUsage(context.Background(), "u-1", "")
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
		writeJSON(w, 404, `{"message":"User not found","error":"Not Found"}`)
	})

	_, err := newProvider(t, stub).GetUsage(context.Background(), "u-1", "")
	if !errors.Is(err, vpn.ErrNotFound) {
		t.Fatalf("404 должен превращаться в ErrNotFound, получили: %v", err)
	}
}

func TestVPNSurfacesPanelMessage(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 400, `{"message":"inbounds must not be empty","error":"Bad Request"}`)
	})

	_, err := newProvider(t, stub).ResolveSquad(context.Background(), "main")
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

func TestVPNDoesNotRetryClientErrors(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 400, `{"message":"bad"}`)
	})

	_, _ = newProvider(t, stub).ResolveSquad(context.Background(), "main")
	if got := stub.requests.Load(); got != 1 {
		t.Fatalf("4xx не должна повторяться, запросов: %d", got)
	}
}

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

func TestVPNEnsureUserIsIdempotent(t *testing.T) {
	var writes atomic.Int64
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		writeJSON(w, 200, `{"response":{
			"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"ACTIVE",
			"trafficLimitBytes":0,"expireAt":"2099-01-01T00:00:00.000Z",
			"hwidDeviceLimit":3,
			"activeInternalSquads":[{"uuid":"sq-1"}]}}`)
	})

	user, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:    "acme-1",
		SquadUUIDs:  []string{"sq-1"},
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

func TestVPNLeavesLimitedUsersAlone(t *testing.T) {
	var writes atomic.Int64
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		writeJSON(w, 200, `{"response":{
			"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"LIMITED",
			"trafficLimitBytes":0,"expireAt":"2099-01-01T00:00:00.000Z",
			"activeInternalSquads":[{"uuid":"sq-1"}]}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:   "acme-1",
		SquadUUIDs: []string{"sq-1"},
		Enabled:    true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if writes.Load() != 0 {
		t.Fatalf("LIMITED не должен переписываться, записей: %d", writes.Load())
	}
}

func TestVPNEnablesDisabledUser(t *testing.T) {
	var patched atomic.Bool
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patched.Store(true)
		}
		writeJSON(w, 200, `{"response":{
			"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"DISABLED",
			"trafficLimitBytes":0,"expireAt":"2099-01-01T00:00:00.000Z",
			"activeInternalSquads":[{"uuid":"sq-1"}]}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username:   "acme-1",
		SquadUUIDs: []string{"sq-1"},
		Enabled:    true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if !patched.Load() {
		t.Fatal("выключенного пользователя надо было включить")
	}
}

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

func TestVPNResolvesSquadByNameAndUUID(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{"response":{"internalSquads":[
			{"uuid":"sq-1","name":"main","inbounds":[{"uuid":"i-1"}]},
			{"uuid":"sq-2","name":"premium","inbounds":[]}]}}`)
	})

	provider := newProvider(t, stub)

	for _, ref := range []string{"main", "MAIN", "sq-1"} {
		t.Run(ref, func(t *testing.T) {
			uuid, err := provider.ResolveSquad(context.Background(), ref)
			if err != nil {
				t.Fatalf("resolve %q: %v", ref, err)
			}
			if uuid != "sq-1" {
				t.Fatalf("по %q получили %q, ждали sq-1", ref, uuid)
			}
		})
	}
}

func TestVPNReportsUnknownSquadWithAvailableNames(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, `{"response":{"internalSquads":[
			{"uuid":"sq-1","name":"main","inbounds":[]},
			{"uuid":"sq-2","name":"premium","inbounds":[]}]}}`)
	})

	_, err := newProvider(t, stub).ResolveSquad(context.Background(), "opechatka")
	if err == nil {
		t.Fatal("неизвестный сквад должен приводить к ошибке")
	}
	for _, want := range []string{"opechatka", "main", "premium"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ошибка должна называть %q: %v", want, err)
		}
	}
}

func TestVPNDoesNotCreateOrChangeSquads(t *testing.T) {
	var wrote atomic.Bool

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			wrote.Store(true)
		}
		writeJSON(w, 200, `{"response":{"internalSquads":[{"uuid":"sq-1","name":"main","inbounds":[]}]}}`)
	})

	if _, err := newProvider(t, stub).ResolveSquad(context.Background(), "main"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if wrote.Load() {
		t.Fatal("бэкенд не должен создавать или менять сквады в панели")
	}
}

func TestVPNSendsExpectedCreateUserPayload(t *testing.T) {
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
		"expireAt":          "2099-01-01T00:00:00Z",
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

func TestVPNOmitsUnsetDeviceLimit(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 404, `{"message":"not found"}`)
			return
		}
		writeJSON(w, 201, `{"response":{"uuid":"u-1","shortUuid":"s-1"}}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username: "acme-1",
		Enabled:  true,
	}); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if strings.Contains(stub.lastBody, "hwidDeviceLimit") {
		t.Fatalf("незаданный лимит устройств не должен отправляться: %s", stub.lastBody)
	}
}

func TestVPNDeleteIsIdempotent(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 404, `{"message":"User not found"}`)
	})

	if err := newProvider(t, stub).DeleteUser(context.Background(), "u-1", ""); err != nil {
		t.Fatalf("повторное удаление должно проходить молча: %v", err)
	}
}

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

func TestVPNTreatsBadRequestAlreadyExistsAsConflict(t *testing.T) {
	var created, patched atomic.Bool

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/users"):
			created.Store(true)
			writeJSON(w, 400, `{"message":"User username already exists","errorCode":"A019"}`)
		case r.Method == http.MethodPatch:
			patched.Store(true)
			writeJSON(w, 200, `{"response":
				{"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"ACTIVE"}}`)
		case strings.Contains(r.URL.Path, "/users/by-username/"):
			writeJSON(w, 404, `{"message":"Not Found"}`)
		default:
			writeJSON(w, 200, `{"response":{"total":1,"users":[
				{"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"ACTIVE"}]}}`)
		}
	})

	account, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username: "acme-1", Enabled: true,
	})
	if err != nil {
		t.Fatalf("панель ответила 400 «already exists» — это конфликт, а не отказ: %v", err)
	}
	if account.UUID != "u-1" || account.ShortUUID != "s-1" {
		t.Fatalf("должны были подобрать существующего пользователя, получили %+v", account)
	}
	if !created.Load() {
		t.Fatal("подготовка: создание не вызывалось")
	}
	if !patched.Load() {
		t.Fatal("найденного после конфликта пользователя надо привести к спецификации, а не принять как есть")
	}
}

func TestVPNReportsWhenPanelHidesExistingUser(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/users"):
			writeJSON(w, 400, `{"message":"User username already exists","errorCode":"A019"}`)
		case strings.Contains(r.URL.Path, "/users/by-username/"):
			writeJSON(w, 404, `{"message":"Not Found"}`)
		default:
			writeJSON(w, 200, `{"response":{"total":0,"users":[]}}`)
		}
	})

	_, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username: "acme-1", Enabled: true,
	})
	if err == nil {
		t.Fatal("если панель и не отдаёт, и не создаёт — это ошибка")
	}
	if !strings.Contains(err.Error(), "already exists but does not return it") {
		t.Fatalf("ошибка должна объяснять противоречие: %v", err)
	}
}

func TestVPNRefusesUserWithoutUUID(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"без опознавателя", `{"response":{"shortUuid":"s-1","username":"acme-1","status":"ACTIVE"}}`},
		{"без shortUuid", `{"response":{"uuid":"u-1","username":"acme-1","status":"ACTIVE"}}`},
		{"чужая форма ответа", `{"response":{"user":{"uuid":"u-1","shortUuid":"s-1"}}}`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					writeJSON(w, 201, c.body)
					return
				}
				writeJSON(w, 404, `{"message":"Not Found"}`)
			})

			_, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
				Username: "acme-1", Enabled: true,
			})
			if err == nil {
				t.Fatal("пользователь без uuid не должен считаться заведённым")
			}
			if !strings.Contains(err.Error(), "without an id or shortUuid") {
				t.Fatalf("ошибка должна называть причину: %v", err)
			}
			if !strings.Contains(err.Error(), "fields:") || !strings.Contains(err.Error(), "answer:") {
				t.Fatalf("ошибка должна показывать поля и сырой ответ: %v", err)
			}
		})
	}
}

func TestVPNAcceptsPanelWithNumericIDInsteadOfUUID(t *testing.T) {
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			writeJSON(w, 201, `{"response":{"id":1311668,"shortUuid":"Uza1emr2_9dApowA",`+
				`"username":"acme-1","status":"ACTIVE","expireAt":"2099-01-01T00:00:00.000Z"}}`)
			return
		}
		writeJSON(w, 404, `{"message":"Not Found"}`)
	})

	account, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username: "acme-1", Enabled: true,
	})
	if err != nil {
		t.Fatalf("панель без поля uuid должна работать: %v", err)
	}
	if account.UUID != "1311668" {
		t.Fatalf("ключом должен стать числовой id, получили %q", account.UUID)
	}
	if account.ShortUUID != "Uza1emr2_9dApowA" {
		t.Fatalf("shortUuid потерялся: %q", account.ShortUUID)
	}
}

func TestVPNSendsNumericIDWhenPanelHasNoUUID(t *testing.T) {
	const user = `{"id":1311668,"shortUuid":"s-1","username":"acme-1","status":"ACTIVE",` +
		`"trafficLimitBytes":0,"expireAt":"2000-01-01T00:00:00.000Z","activeInternalSquads":[]}`

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodPatch {
			writeJSON(w, 200, `{"response":`+user+`}`)
			return
		}
		writeJSON(w, 404, `{"message":"Not Found"}`)
	})

	if _, err := newProvider(t, stub).EnsureUser(context.Background(), vpn.UserSpec{
		Username: "acme-1", Enabled: true,
	}); err != nil {
		t.Fatalf("обновление: %v", err)
	}

	sent := stub.lastBody
	if !strings.Contains(sent, `"id":1311668`) {
		t.Fatalf("в запросе на обновление должен быть id панели: %s", sent)
	}
	if strings.Contains(sent, `"uuid"`) {
		t.Fatalf("пустой uuid не должен уходить в панель: %s", sent)
	}
}

func TestVPNFallsBackToShortUUIDForReads(t *testing.T) {
	var asked []string

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)

		if strings.HasSuffix(r.URL.Path, "/api/users/short-1") {
			writeJSON(w, 200, `{"response":{"id":7,"shortUuid":"short-1","username":"acme-1",
				"status":"ACTIVE","userTraffic":{"usedTrafficBytes":4096}}}`)
			return
		}
		writeJSON(w, 404, `{"message":"Not Found"}`)
	})

	usage, err := newProvider(t, stub).GetUsage(context.Background(), "7", "short-1")
	if err != nil {
		t.Fatalf("панель принимает shortUuid, а не числовой id: %v", err)
	}
	if usage.CounterBytes != 4096 {
		t.Fatalf("счётчик %d, ждали 4096", usage.CounterBytes)
	}
	if len(asked) != 2 {
		t.Fatalf("должны были попробовать оба опознавателя, попыток: %v", asked)
	}
}

func TestVPNDeleteTriesBothIdentifiers(t *testing.T) {
	var deleted []string

	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeJSON(w, 404, `{"message":"Not Found"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/short-1") {
			deleted = append(deleted, r.URL.Path)
			writeJSON(w, 200, `{"response":{"isDeleted":true}}`)
			return
		}
		writeJSON(w, 404, `{"message":"Not Found"}`)
	})

	if err := newProvider(t, stub).DeleteUser(context.Background(), "7", "short-1"); err != nil {
		t.Fatalf("удаление: %v", err)
	}
	if len(deleted) != 1 {
		t.Fatalf("пользователь должен быть удалён по shortUuid, удалено: %v", deleted)
	}
}

func TestVPNNeverHandsSubscriptionExpiryToPanel(t *testing.T) {
	bodies := make(chan string, 4)
	stub := newPanelStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, `{"response":{
				"uuid":"u-1","shortUuid":"s-1","username":"acme-1","status":"DISABLED",
				"trafficLimitBytes":0,"expireAt":"2026-09-01T00:00:00.000Z",
				"activeInternalSquads":[]}}`)
		default:
			writeJSON(w, 200, `{"response":{"uuid":"u-1","shortUuid":"s-1"}}`)
		}
	})

	provider := newProvider(t, stub)
	for _, enabled := range []bool{true, false} {
		if _, err := provider.EnsureUser(context.Background(), vpn.UserSpec{
			Username: "acme-1", Enabled: enabled,
		}); err != nil {
			t.Fatalf("ensure user (enabled=%v): %v", enabled, err)
		}
		bodies <- stub.lastBody
	}
	close(bodies)

	for body := range bodies {
		if !strings.Contains(body, `"expireAt":"2099-01-01T00:00:00Z"`) {
			t.Fatalf("панели нельзя отдавать срок подписки, отправлено: %s", body)
		}
	}
}
