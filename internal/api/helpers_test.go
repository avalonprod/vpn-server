package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/spaceszone/vpn-server/internal/service"
	"github.com/spaceszone/vpn-server/pkg/jwt"
)

func testRouter() http.Handler {
	services := service.New(nil, nil, jwt.New("test-secret-value-16", time.Hour), service.Config{})
	return New(services, Config{}).Router()
}

func doRequest(t *testing.T, router http.Handler, method, path, authorization string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}
