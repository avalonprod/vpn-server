package tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/member"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

// limitedRouter — роутер с включённым ограничением частоты. Собирается один раз
// на тест, потому что счётчики живут внутри роутера.
func limitedRouter(t *testing.T) http.Handler {
	t.Helper()

	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}

	activityLog := activity.NewService(nil)
	admins := admin.NewService(nil, nil, nil, activityLog, nil, tokens, admin.Config{})
	members := member.NewService(nil, nil, nil, nil, nil, member.Config{})
	return api.New(admins, location.NewService(nil, "USD"), activityLog, members, api.Config{
		RateLimitEnabled: true,
	}).Router()
}

func post(handler http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestLoginIsRateLimited(t *testing.T) {
	handler := limitedRouter(t)
	body := `{"email":"a@b.com","password":"supersecret"}`

	limited := false
	for i := range 40 {
		rec := post(handler, "/api/v1/auth/login", body)
		if rec.Code == http.StatusTooManyRequests {
			limited = true

			if rec.Header().Get("Retry-After") == "" {
				t.Error("429 must carry Retry-After")
			}
			if !strings.Contains(rec.Body.String(), "retry_after") {
				t.Errorf("429 body must tell when to retry: %s", rec.Body.String())
			}
			t.Logf("ограничение сработало на попытке %d", i+1)
			break
		}
	}

	if !limited {
		t.Fatal("40 login attempts in a row must hit the rate limit")
	}
}

func TestRateLimitIsPerRoute(t *testing.T) {
	handler := limitedRouter(t)

	// Исчерпываем лимит логина.
	for range 40 {
		post(handler, "/api/v1/auth/login", `{"email":"a@b.com","password":"supersecret"}`)
	}

	// Регистрация считается отдельно и не должна пострадать.
	rec := post(handler, "/api/v1/auth/register", `{}`)
	if rec.Code == http.StatusTooManyRequests {
		t.Fatal("register must have its own budget, not share it with login")
	}
}

func TestRateLimitDisabledByDefaultInTests(t *testing.T) {
	// Обычный тестовый роутер собирается без ограничения, иначе остальные
	// тесты начали бы падать от собственной интенсивности.
	for range 40 {
		rec := request(t, http.MethodPost, "/api/v1/auth/login", "",
			`{"email":"a@b.com","password":"supersecret"}`)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatal("rate limiting must be off unless explicitly enabled")
		}
	}
}
