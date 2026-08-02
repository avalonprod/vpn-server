package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/docs"
	"github.com/spaceszone/vpn-server/internal/service"
)

// notDocumented — служебные маршруты, которых нет в спецификации.
var notDocumented = map[string]bool{
	"/docs":         true,
	"/openapi.yaml": true,
}

// TestEveryRouteIsDocumented следит, чтобы новый эндпоинт не забыли
// добавить в docs/openapi.yaml.
func TestEveryRouteIsDocumented(t *testing.T) {
	router := New(&service.Service{}).Router()
	spec := string(docs.OpenAPI)

	walk := func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(route, "/")
		if route == "" || notDocumented[route] {
			return nil
		}
		if !strings.Contains(spec, route+":") {
			t.Errorf("маршрут %s %s не описан в docs/openapi.yaml", method, route)
		}
		return nil
	}

	if err := chi.Walk(router.(*chi.Mux), walk); err != nil {
		t.Fatalf("обход маршрутов: %v", err)
	}
}
