package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/service"
)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type resendActivationRequest struct {
	Email string `json:"email"`
}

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

func (a *API) activate(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")

	if err := a.services.Auth.Activate(r.Context(), token); err != nil {
		reason := "activation_failed"
		if errors.Is(err, service.ErrActivationInvalid) {
			reason = "invalid_activation_token"
		} else {
			slog.Error("activation failed", "error", err)
		}
		redirect(w, r, a.services.Auth.FrontendLoginURL(), map[string]string{"error": reason})
		return
	}

	redirect(w, r, a.services.Auth.FrontendCreatePasswordURL(), map[string]string{"token": token})
}

func (a *API) resendActivation(w http.ResponseWriter, r *http.Request) {
	var in resendActivationRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	status, err := a.services.Auth.ResendActivation(r.Context(), in.Email)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *API) activationInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.services.Auth.ActivationInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) setPassword(w http.ResponseWriter, r *http.Request) {
	var in service.SetPasswordInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.services.Auth.SetPassword(r.Context(), in); err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "password_created",
		"login_url": a.services.Auth.FrontendLoginURL(),
	})
}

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

func (a *API) inviteInfo(w http.ResponseWriter, r *http.Request) {
	invite, err := a.services.Auth.InviteInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invite)
}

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

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	admin := adminFromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"admin":       admin,
		"permissions": admin.EffectivePermissions(),
	})
}

func (a *API) listLocations(w http.ResponseWriter, r *http.Request) {
	locations, err := a.services.Locations.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"locations": locations})
}

func redirect(w http.ResponseWriter, r *http.Request, rawURL string, params map[string]string) {
	target, err := url.Parse(rawURL)
	if err != nil {
		writeError(w, err)
		return
	}

	query := target.Query()
	for key, value := range params {
		query.Set(key, value)
	}
	target.RawQuery = query.Encode()

	http.Redirect(w, r, target.String(), http.StatusFound)
}
