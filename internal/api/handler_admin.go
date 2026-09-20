package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/spaceszone/vpn-server/internal/apperr"
)

const ctxKeyAdmin ctxKey = "platform-admin"

func (a *API) adminRoutes(r chi.Router) {
	authIP := newLimiter(10, 10*time.Second)
	readIP := newLimiter(120, time.Second)
	readAdmin := newLimiter(60, time.Second)
	r.Route("/admin", func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "private, no-store")
				w.Header().Set("Pragma", "no-cache")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.Header().Set("Referrer-Policy", "no-referrer")
				if !a.cfg.AdminAuth.Enabled() || a.cfg.AdminData == nil {
					writeError(w, apperr.ErrNotFound)
					return
				}
				if ok, retry := readIP.allow(clientIP(r)); !ok {
					writeTooManyRequests(w, retry)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r.Post("/auth", func(w http.ResponseWriter, r *http.Request) {
			if ok, retry := authIP.allow(clientIP(r)); !ok {
				writeTooManyRequests(w, retry)
				return
			}
			a.adminLogin(w, r)
		})
		r.Group(func(r chi.Router) {
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					token, ok := bearerToken(r)
					if !ok || len(r.Header.Values("Authorization")) != 1 {
						writeError(w, apperr.ErrUnauthorized)
						return
					}
					ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
					defer cancel()
					session, err := a.cfg.AdminAuth.Authenticate(ctx, token)
					if err != nil {
						writeError(w, err)
						return
					}
					if ok, retry := readAdmin.allow(strconv.FormatInt(session.AdminID, 10)); !ok {
						writeTooManyRequests(w, retry)
						return
					}
					slog.Info("platform admin access", "admin_id", session.AdminID, "method", r.Method, "path", r.URL.Path)
					next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, ctxKeyAdmin, session)))
				})
			})
			r.Get("/me", func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, r.Context().Value(ctxKeyAdmin))
			})
			r.Post("/logout", a.adminLogout)
			r.Get("/overview", a.adminOverview)
			r.Get("/organizations", a.adminOrganizations)
			r.Get("/organizations/{id}", a.adminOrganization)
			r.Get("/leads", a.adminOrganizations)
			r.Get("/servers", a.adminServers)
		})
	})
}

func (a *API) adminLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 20*1024)
	var req struct {
		InitData string `json:"init_data"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, apperr.Invalid("invalid JSON body"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := a.cfg.AdminAuth.Exchange(ctx, req.InitData)
	if err != nil {
		writeError(w, err)
		return
	}
	slog.Info("platform admin login", "admin_id", res.AdminID)
	writeJSON(w, http.StatusOK, res)
}

func (a *API) adminLogout(w http.ResponseWriter, r *http.Request) {
	token, _ := bearerToken(r)
	if err := a.cfg.AdminAuth.Logout(r.Context(), token); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) adminOverview(w http.ResponseWriter, r *http.Request) {
	res, err := a.cfg.AdminData.Overview(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func adminPage(r *http.Request) (string, int, error) {
	query, err := parseAdminQuery(r)
	if err != nil {
		return "", 0, err
	}
	limit := 50
	if raw := query["limit"]; raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			return "", 0, apperr.Invalid("limit must be between 1 and 100")
		}
	}
	return query["cursor"], limit, nil
}

func parseAdminQuery(r *http.Request) (map[string]string, error) {
	if len(r.URL.RawQuery) > 256 {
		return nil, apperr.Invalid("query too long")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, apperr.Invalid("invalid query")
	}
	out := map[string]string{}
	for key, entries := range values {
		if (key != "limit" && key != "cursor") || len(entries) != 1 {
			return nil, apperr.Invalid("only cursor and limit are accepted")
		}
		out[key] = entries[0]
	}
	return out, nil
}

func (a *API) adminOrganizations(w http.ResponseWriter, r *http.Request) {
	cursor, limit, err := adminPage(r)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := a.cfg.AdminData.Organizations(r.Context(), cursor, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) adminOrganization(w http.ResponseWriter, r *http.Request) {
	res, err := a.cfg.AdminData.Organization(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) adminServers(w http.ResponseWriter, r *http.Request) {
	cursor, limit, err := adminPage(r)
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := a.cfg.AdminData.Servers(r.Context(), cursor, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
