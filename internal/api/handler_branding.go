package api

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/cors"

	"github.com/spaceszone/vpn-server/internal/apperr"
)

func (a *API) branding(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	domain, err := brandingDomain(r)
	if err != nil {
		writeError(w, err)
		return
	}
	brand, matched, err := a.users.BrandingByDomain(r.Context(), domain)
	if err != nil {
		writeError(w, err)
		return
	}
	if !matched {
		writeJSON(w, http.StatusOK, struct{}{})
		return
	}
	writeJSON(w, http.StatusOK, brand)
}

func brandingDomain(r *http.Request) (string, error) {
	if origins, present := r.Header["Origin"]; present {
		if len(origins) != 1 {
			return "", apperr.Invalid("invalid Origin")
		}
		origin, ok := parseOrigin(origins[0])
		if !ok {
			return "", apperr.Invalid("invalid Origin")
		}
		return customOriginDomain(origin), nil
	}
	host, err := url.Parse("https://" + r.Host)
	if err != nil || !validAuthority(host) || host.Host != r.Host {
		return "", apperr.Invalid("invalid Host")
	}
	return strings.TrimSuffix(host.Hostname(), "."), nil
}

func parseOrigin(raw string) (*url.URL, bool) {
	origin, err := url.Parse(raw)
	if err != nil || !validAuthority(origin) || (origin.Scheme != "http" && origin.Scheme != "https") ||
		raw != origin.Scheme+"://"+origin.Host {
		return nil, false
	}
	return origin, true
}

func validAuthority(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil || u.Opaque != "" ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Hostname() == "" {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

func customOriginDomain(origin *url.URL) string {
	if origin.Scheme != "https" || (origin.Port() != "" && origin.Port() != "443") {
		return ""
	}
	return origin.Hostname()
}

func (a *API) configuredOrigin(origin string) bool {
	for _, allowed := range a.cfg.AllowedOrigins {
		allowed, candidate := strings.ToLower(allowed), strings.ToLower(origin)
		if allowed == "*" || allowed == candidate {
			return true
		}
		if before, after, ok := strings.Cut(allowed, "*"); ok &&
			len(candidate) >= len(before)+len(after) &&
			strings.HasPrefix(candidate, before) && strings.HasSuffix(candidate, after) {
			return true
		}
	}
	return false
}

func (a *API) cors(next http.Handler) http.Handler {
	opts := cors.Options{
		AllowedOrigins: a.cfg.AllowedOrigins,
		AllowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut,
			http.MethodPatch, http.MethodDelete, http.MethodOptions},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		ExposedHeaders:   []string{"Retry-After"},
		AllowCredentials: false,
		MaxAge:           300,
	}
	standard := cors.Handler(opts)(next)
	opts.AllowedOrigins = nil
	opts.AllowOriginFunc = func(_ *http.Request, _ string) bool { return true }
	custom := cors.Handler(opts)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" || a.configuredOrigin(origin) ||
			!strings.HasPrefix(r.URL.Path, "/api/v1/") || strings.HasPrefix(r.URL.Path, "/api/v1/admin") ||
			len(r.Header.Values("Origin")) != 1 {
			standard.ServeHTTP(w, r)
			return
		}
		parsed, ok := parseOrigin(origin)
		if !ok {
			standard.ServeHTTP(w, r)
			return
		}
		_, matched, err := a.users.BrandingByDomain(r.Context(), customOriginDomain(parsed))
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Add("Vary", "Origin")
			writeError(w, err)
			return
		}
		if matched {
			custom.ServeHTTP(w, r)
			return
		}
		standard.ServeHTTP(w, r)
	})
}
