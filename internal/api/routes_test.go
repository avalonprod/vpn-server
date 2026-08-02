package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/docs"
)

var notDocumented = map[string]bool{
	"/docs":         true,
	"/openapi.yaml": true,
}

func TestEveryRouteIsDocumented(t *testing.T) {
	router := testRouter()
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

	if err := chi.Walk(router.(*chi.Mux), walk); err != nil {
		t.Fatalf("walk routes: %v", err)
	}
}

func TestProtectedRoutesRequireToken(t *testing.T) {
	router := testRouter()

	protected := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/me"},
		{http.MethodGet, "/api/v1/permissions"},
		{http.MethodGet, "/api/v1/admins"},
		{http.MethodPost, "/api/v1/admins/invites"},
		{http.MethodDelete, "/api/v1/admins/000000000000000000000000"},
		{http.MethodGet, "/api/v1/users"},
		{http.MethodPost, "/api/v1/users"},
		{http.MethodGet, "/api/v1/servers"},
		{http.MethodPost, "/api/v1/servers"},
	}

	for _, route := range protected {
		rec := doRequest(t, router, route.method, route.path, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: expected 401, got %d", route.method, route.path, rec.Code)
		}
	}
}

func TestInvalidTokenIsRejected(t *testing.T) {
	router := testRouter()

	for _, header := range []string{"", "Bearer", "Bearer ", "Basic abc", "Bearer not-a-jwt"} {
		rec := doRequest(t, router, http.MethodGet, "/api/v1/me", header)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("authorization %q: expected 401, got %d", header, rec.Code)
		}
	}
}
