package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/service"
)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type resendVerificationRequest struct {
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

func (a *API) verifyEmail(w http.ResponseWriter, r *http.Request) {
	auth, err := a.services.Auth.VerifyEmail(r.Context(), r.URL.Query().Get("token"))
	if err != nil {
		reason := "verification_failed"
		if errors.Is(err, service.ErrVerificationInvalid) {
			reason = "invalid_verification_token"
		} else {
			slog.Error("email verification failed", "error", err)
		}
		redirect(w, r, a.services.Auth.FrontendLoginURL(), map[string]string{"error": reason})
		return
	}

	redirect(w, r, a.services.Auth.FrontendDashboardURL(), map[string]string{
		"token":      auth.Token,
		"expires_at": auth.ExpiresAt.Format(time.RFC3339),
	})
}

func (a *API) resendVerification(w http.ResponseWriter, r *http.Request) {
	var in resendVerificationRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	status, err := a.services.Auth.ResendVerification(r.Context(), in.Email)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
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
		"admin":        admin,
		"permissions":  admin.EffectivePermissions(),
		"verification": a.services.Auth.VerificationStatus(r.Context(), admin),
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
