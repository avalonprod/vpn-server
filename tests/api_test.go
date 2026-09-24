package tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/docs"
	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/server"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

var notDocumented = map[string]bool{
	"/docs":         true,
	"/openapi.yaml": true,
}

func testRouter() http.Handler {
	tokens, err := jwt.NewManager(testSecret)
	if err != nil {
		panic(err)
	}

	activityLog := activity.NewService(nil)
	users := user.NewService(nil, nil, nil, activityLog, nil, nil, tokens, user.Config{})
	billingService := billing.NewService(nil, nil, activityLog, nil, nil, nil, nil, billing.Config{})
	return api.New(users, server.NewService(nil), billingService, api.Config{
		ExposeDocs: true,
	}).Router()
}

func request(t *testing.T, method, path, authorization, body string) *httptest.ResponseRecorder {
	t.Helper()

	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}

	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}

	rec := httptest.NewRecorder()
	testRouter().ServeHTTP(rec, req)
	return rec
}

func TestEveryRouteIsDocumented(t *testing.T) {
	spec := string(docs.OpenAPI)

	walk := func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(route, "/")
		if route == "" || notDocumented[route] {
			return nil
		}
		if !strings.Contains(spec, route+":") {
			t.Errorf("route %s %s is missing in docs/openapi.yaml", method, route)
		}
		return nil
	}

	if err := chi.Walk(testRouter().(*chi.Mux), walk); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
}

func TestOnlyExpectedRoutesExist(t *testing.T) {
	expected := map[string]bool{
		"POST /api/v1/admin/auth":              true,
		"GET /api/v1/admin/me":                 true,
		"POST /api/v1/admin/logout":            true,
		"GET /api/v1/admin/overview":           true,
		"GET /api/v1/admin/organizations":      true,
		"GET /api/v1/admin/organizations/{id}": true,
		"GET /api/v1/admin/leads":              true,
		"GET /api/v1/admin/servers":            true,

		"GET /health":                     true,
		"GET /docs":                       true,
		"GET /openapi.yaml":               true,
		"GET /api/v1/branding":            true,
		"GET /s/{token}":                  true,
		"GET /connect/{token}":            true,
		"GET /api/v1/connection/{token}":  true,
		"GET /api/v1/probes/targets":      true,
		"POST /api/v1/probes/report":      true,
		"POST /api/v1/auth/register":      true,
		"POST /api/v1/auth/verify":        true,
		"POST /api/v1/auth/verify/resend": true,
		"POST /api/v1/auth/login":         true,

		"POST /api/v1/auth/password/forgot":       true,
		"GET /api/v1/auth/password/reset/{token}": true,
		"POST /api/v1/auth/password/reset":        true,

		"POST /api/v1/auth/refresh":        true,
		"POST /api/v1/auth/logout":         true,
		"GET /api/v1/auth/invites/{token}": true,
		"POST /api/v1/auth/invites/accept": true,
		"GET /api/v1/me":                   true,
		"PATCH /api/v1/me":                 true,
		"POST /api/v1/me/password":         true,
		"GET /api/v1/me/connection":        true,
		"GET /api/v1/me/sessions":          true,
		"DELETE /api/v1/me/sessions":       true,
		"PATCH /api/v1/organization":       true,
		"GET /api/v1/servers":              true,
		"GET /api/v1/vpn/status":           true,
		"GET /api/v1/plans":                true,
		"GET /api/v1/billing":              true,
		"GET /api/v1/billing/invoices":     true,

		"GET /api/v1/billing/invoices/{id}/payment":  true,
		"POST /api/v1/billing/invoices/{id}/payment": true,
		"POST /api/v1/webhooks/nowpayments":          true,

		"POST /api/v1/webhooks/cloudpayments/{event}": true,
		"POST /api/v1/billing/3ds/{id}":               true,
		"PUT /api/v1/billing/auto-renew":              true,
		"GET /api/v1/billing/cards":                   true,
		"POST /api/v1/billing/cards":                  true,
		"DELETE /api/v1/billing/cards/{id}":           true,
		"PUT /api/v1/billing/cards/{id}/default":      true,

		"POST /api/v1/billing/subscription": true,
		"POST /api/v1/billing/plan-request": true,
		"PUT /api/v1/billing/plan":          true,
		"POST /api/v1/billing/cancel":       true,
		"POST /api/v1/billing/resume":       true,
		"GET /api/v1/users":                 true,
		"POST /api/v1/users":                true,
		"POST /api/v1/users/import":         true,
		"GET /api/v1/users/{id}":            true,
		"PATCH /api/v1/users/{id}":          true,
		"DELETE /api/v1/users/{id}":         true,
		"PUT /api/v1/users/{id}/role":       true,
		"POST /api/v1/users/{id}/invite":    true,
	}

	found := map[string]bool{}
	walk := func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		found[method+" "+strings.TrimSuffix(route, "/")] = true
		return nil
	}
	if err := chi.Walk(testRouter().(*chi.Mux), walk); err != nil {
		t.Fatalf("walk routes: %v", err)
	}

	for route := range found {
		if !expected[route] {
			t.Errorf("unexpected route is still registered: %s", route)
		}
	}
	for route := range expected {
		if !found[route] {
			t.Errorf("route is missing: %s", route)
		}
	}
}

func TestProtectedRoutesRequireToken(t *testing.T) {
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/me"},
		{http.MethodPatch, "/api/v1/me"},
		{http.MethodPost, "/api/v1/me/password"},
		{http.MethodGet, "/api/v1/me/connection"},
		{http.MethodGet, "/api/v1/me/connection"},
		{http.MethodGet, "/api/v1/me/sessions"},
		{http.MethodDelete, "/api/v1/me/sessions"},
		{http.MethodPatch, "/api/v1/organization"},
		{http.MethodGet, "/api/v1/vpn/status"},
		{http.MethodGet, "/api/v1/plans"},
		{http.MethodGet, "/api/v1/billing"},
		{http.MethodPost, "/api/v1/billing/subscription"},
		{http.MethodPost, "/api/v1/billing/plan-request"},
		{http.MethodPost, "/api/v1/billing/cancel"},
		{http.MethodGet, "/api/v1/billing/cards"},
		{http.MethodPost, "/api/v1/billing/cards"},
		{http.MethodPut, "/api/v1/billing/auto-renew"},
		{http.MethodDelete, "/api/v1/billing/cards/000000000000000000000000"},
		{http.MethodGet, "/api/v1/users"},
		{http.MethodPost, "/api/v1/users"},
		{http.MethodGet, "/api/v1/users/000000000000000000000000"},
		{http.MethodPatch, "/api/v1/users/000000000000000000000000"},
		{http.MethodDelete, "/api/v1/users/000000000000000000000000"},
	}

	for _, route := range routes {
		rec := request(t, route.method, route.path, "", "{}")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: expected 401, got %d", route.method, route.path, rec.Code)
		}
	}
}

func TestMeRequiresValidToken(t *testing.T) {
	for _, authorization := range []string{"", "Bearer", "Bearer ", "Basic abc", "Bearer not-a-jwt"} {
		rec := request(t, http.MethodGet, "/api/v1/me", authorization, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("authorization %q: expected 401, got %d", authorization, rec.Code)
		}
	}
}

func TestHealth(t *testing.T) {
	rec := request(t, http.MethodGet, "/health", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("unexpected body: %v", body)
	}
}

func TestRegisterValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"пустое тело", `{}`},
		{"нет имени", `{"name":"","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"битый email", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"not-an-email","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"короткий пароль", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"short","password_confirm":"short","accepted_terms":true}`},
		{"пароли не совпадают", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"other","accepted_terms":true}`},
		{"условия не приняты", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":false}`},
		{"team_size = 0", `{"name":"R","company_name":"Acme","team_size":0,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"контакт длиннее предела", `{"name":"R","company_name":"Acme","team_size":5,"contact":"` + strings.Repeat("a", 201) + `","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"контакт с переводом строки", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman\nBcc: victim@acme.com","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"контакта нет", `{"name":"R","company_name":"Acme","team_size":5,"email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"контакт из одних пробелов", `{"name":"R","company_name":"Acme","team_size":5,"contact":"   ","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"лишнее поле", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true,"server_codes":["almaty"]}`},
		{"лишнее поле внутри utm", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true,"utm":{"source":"yandex","extra":"x"}}`},
		{"utm не объект", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true,"utm":"yandex"}`},
		{"число внутри utm", `{"name":"R","company_name":"Acme","team_size":5,"contact":"@roman","email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true,"utm":{"source":1}}`},
		{"не json", `hello`},
	}

	for _, c := range cases {
		rec := request(t, http.MethodPost, "/api/v1/auth/register", "", c.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d (%s)", c.name, rec.Code, rec.Body.String())
		}
	}
}

func TestVerifyRejectsMalformedCodeWithoutTouchingTheDatabase(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"пусто", `{}`},
		{"кода нет", `{"email":"a@acme.com"}`},
		{"пять цифр", `{"email":"a@acme.com","code":"12345"}`},
		{"семь цифр", `{"email":"a@acme.com","code":"1234567"}`},
		{"буквы", `{"email":"a@acme.com","code":"12345a"}`},
		{"почта не почта", `{"email":"acme","code":"123456"}`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := request(t, http.MethodPost, "/api/v1/auth/verify", "", c.body)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("ожидали 400, получили %d", rec.Code)
			}
			if strings.Contains(rec.Body.String(), "not found") {
				t.Fatalf("ответ не должен различать причины: %s", rec.Body.String())
			}
		})
	}
}

func TestRefreshRejectsUnknownToken(t *testing.T) {
	cases := []struct {
		name string
		body string
		code int
	}{
		{"пустой токен", `{"refresh_token":""}`, http.StatusUnauthorized},
		{"нет поля", `{}`, http.StatusUnauthorized},
		{"лишнее поле", `{"refresh_token":"a","extra":1}`, http.StatusBadRequest},
		{"не json", `hello`, http.StatusBadRequest},
	}

	for _, c := range cases {
		rec := request(t, http.MethodPost, "/api/v1/auth/refresh", "", c.body)
		if rec.Code != c.code {
			t.Errorf("%s: expected %d, got %d (%s)", c.name, c.code, rec.Code, rec.Body.String())
		}
	}
}

func TestLogoutIsIdempotent(t *testing.T) {
	rec := request(t, http.MethodPost, "/api/v1/auth/logout", "", `{"refresh_token":""}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
}

func TestCORSHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/locations", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Access-Control-Request-Method", http.MethodGet)

	rec := httptest.NewRecorder()
	testRouter().ServeHTTP(rec, req)

	if rec.Header().Get("Access-Control-Allow-Origin") == "" {
		t.Fatal("CORS headers must be present")
	}
}

func TestNothingAcceptsEmailChange(t *testing.T) {
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodPatch, "/api/v1/me"},
		{http.MethodPost, "/api/v1/me/password"},
		{http.MethodPatch, "/api/v1/organization"},
		{http.MethodPatch, "/api/v1/users/000000000000000000000000"},
	}

	for _, route := range routes {
		rec := request(t, route.method, route.path, "", `{"email":"new@acme.com"}`)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: expected 401 without token, got %d", route.method, route.path, rec.Code)
		}
	}

	for name, value := range map[string]any{
		"UpdateProfileReq":      user.UpdateProfileReq{},
		"UpdatePasswordReq":     user.UpdatePasswordReq{},
		"UpdateOrganizationReq": user.UpdateOrganizationReq{},
		"UpdateUserReq":         user.UpdateUserReq{},
	} {
		typ := reflect.TypeOf(value)
		for i := 0; i < typ.NumField(); i++ {
			if strings.Contains(strings.ToLower(typ.Field(i).Name), "email") {
				t.Errorf("%s must not carry an email field: %s", name, typ.Field(i).Name)
			}
		}
	}
}

func TestStoreCannotChangeEmail(t *testing.T) {
	typ := reflect.TypeOf(&user.Store{})
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		if strings.HasPrefix(name, "Update") && strings.Contains(strings.ToLower(name), "email") {
			t.Errorf("store must not expose an email update: %s", name)
		}
	}
}
