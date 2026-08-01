package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/service"
)

type ctxKey string

const ctxKeyAdmin ctxKey = "admin"

// authMiddleware проверяет Bearer-токен и кладёт админа в контекст.
func (a *API) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(header, "Bearer ")
		if !ok || strings.TrimSpace(token) == "" {
			writeError(w, service.ErrUnauthorized)
			return
		}

		admin, err := a.services.Auth.Authenticate(r.Context(), strings.TrimSpace(token))
		if err != nil {
			writeError(w, err)
			return
		}

		ctx := context.WithValue(r.Context(), ctxKeyAdmin, admin)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// adminFromContext достаёт текущего админа.
func adminFromContext(ctx context.Context) *model.Admin {
	admin, _ := ctx.Value(ctxKeyAdmin).(*model.Admin)
	return admin
}
