package tests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/docs"
	"github.com/spaceszone/vpn-server/internal/api"
	"github.com/spaceszone/vpn-server/internal/service"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

var notDocumented = map[string]bool{
	"/docs":         true,
	"/openapi.yaml": true,
}

func testRouter() http.Handler {
	services := service.New(nil, nil, jwt.New(testSecret, time.Hour), service.Config{})
	return api.New(services, api.Config{}).Router()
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
		"GET /health":                     true,
		"GET /docs":                       true,
		"GET /openapi.yaml":               true,
		"GET /api/v1/locations":           true,
		"POST /api/v1/auth/register":      true,
		"GET /api/v1/auth/verify":         true,
		"POST /api/v1/auth/verify/resend": true,
		"POST /api/v1/auth/login":         true,
		"GET /api/v1/me":                  true,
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

func TestMeRequiresToken(t *testing.T) {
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
		{"нет имени", `{"name":"","company_name":"Acme","team_size":5,"email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"битый email", `{"name":"R","company_name":"Acme","team_size":5,"email":"not-an-email","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"короткий пароль", `{"name":"R","company_name":"Acme","team_size":5,"email":"a@b.com","password":"short","password_confirm":"short","accepted_terms":true}`},
		{"пароли не совпадают", `{"name":"R","company_name":"Acme","team_size":5,"email":"a@b.com","password":"supersecret","password_confirm":"other","accepted_terms":true}`},
		{"условия не приняты", `{"name":"R","company_name":"Acme","team_size":5,"email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":false}`},
		{"team_size = 0", `{"name":"R","company_name":"Acme","team_size":0,"email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true}`},
		{"лишнее поле", `{"name":"R","company_name":"Acme","team_size":5,"email":"a@b.com","password":"supersecret","password_confirm":"supersecret","accepted_terms":true,"server_codes":["almaty"]}`},
		{"не json", `hello`},
	}

	for _, c := range cases {
		rec := request(t, http.MethodPost, "/api/v1/auth/register", "", c.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: expected 400, got %d (%s)", c.name, rec.Code, rec.Body.String())
		}
	}
}

func TestVerifyWithoutTokenRedirectsWithError(t *testing.T) {
	rec := request(t, http.MethodGet, "/api/v1/auth/verify", "", "")

	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", rec.Code)
	}
	if location := rec.Header().Get("Location"); !strings.Contains(location, "error=link_used_or_expired") {
		t.Fatalf("unexpected redirect: %s", location)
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
