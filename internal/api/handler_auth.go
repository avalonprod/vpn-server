package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/service"
)

// POST /api/v1/auth/register — регистрация организации и её владельца.
func (a *API) register(w http.ResponseWriter, r *http.Request) {
	var in service.RegisterInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.services.Auth.Register(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// POST /api/v1/auth/login — вход админа.
func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in loginRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.services.Auth.Login(r.Context(), in.Email, in.Password)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// GET /api/v1/auth/activate?token=... — подтверждение почты по ссылке из письма.
// Всегда редиректит на страницу логина фронтенда.
func (a *API) activate(w http.ResponseWriter, r *http.Request) {
	target, err := url.Parse(a.services.Auth.FrontendLoginURL())
	if err != nil {
		writeError(w, err)
		return
	}

	query := target.Query()
	if err := a.services.Auth.Activate(r.Context(), r.URL.Query().Get("token")); err != nil {
		if errors.Is(err, service.ErrActivationInvalid) {
			query.Set("error", "invalid_activation_token")
		} else {
			slog.Error("activation failed", "error", err)
			query.Set("error", "activation_failed")
		}
	} else {
		query.Set("activated", "1")
	}
	target.RawQuery = query.Encode()

	http.Redirect(w, r, target.String(), http.StatusFound)
}

// GET /api/v1/locations — каталог локаций для выбора при регистрации.
func (a *API) listLocations(w http.ResponseWriter, r *http.Request) {
	locations, err := a.services.Locations.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"locations": locations})
}

// GET /api/v1/auth/invites/{token} — данные приглашения.
func (a *API) inviteInfo(w http.ResponseWriter, r *http.Request) {
	invite, err := a.services.Auth.InviteInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invite)
}

// POST /api/v1/auth/invites/{token}/accept — принять приглашение и создать админа.
func (a *API) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var in service.AcceptInviteInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.services.Auth.AcceptInvite(r.Context(), chi.URLParam(r, "token"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

// GET /api/v1/me — текущий админ и его эффективные права.
func (a *API) me(w http.ResponseWriter, r *http.Request) {
	admin := adminFromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"admin":       admin,
		"permissions": admin.EffectivePermissions(),
	})
}
