package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/apperr"
)

type resendVerificationRequest struct {
	Email string `json:"email"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	var in admin.SignUpUserReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.admins.SignUp(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (a *API) verifyEmail(w http.ResponseWriter, r *http.Request) {
	if err := a.admins.VerifyEmail(r.Context(), r.URL.Query().Get("token")); err != nil {
		reason := "verification_failed"
		if errors.Is(err, apperr.ErrVerificationInvalid) {
			reason = "link_used_or_expired"
		} else {
			slog.Error("email verification failed", "error", err)
		}
		redirect(w, r, a.admins.FrontendURL(), map[string]string{"error": reason})
		return
	}

	redirect(w, r, a.admins.FrontendURL(), map[string]string{"verified": "true"})
}

func (a *API) resendVerification(w http.ResponseWriter, r *http.Request) {
	var in resendVerificationRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	status, err := a.admins.ResendVerification(r.Context(), in.Email)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in admin.SignInUserReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.admins.SignIn(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) refresh(w http.ResponseWriter, r *http.Request) {
	var in refreshRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	pair, err := a.admins.Refresh(r.Context(), in.RefreshToken)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pair)
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	var in refreshRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.admins.Logout(r.Context(), in.RefreshToken); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())

	org, err := a.admins.Organization(r.Context(), account)
	if err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"admin":        account,
		"organization": org,
		"permissions":  account.EffectivePermissions(),
		"verification": a.admins.VerificationStatus(r.Context(), account),
	})
}

func (a *API) updateProfile(w http.ResponseWriter, r *http.Request) {
	var in admin.UpdateProfileReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	account, err := a.admins.UpdateProfile(r.Context(), adminFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, account)
}

func (a *API) updatePassword(w http.ResponseWriter, r *http.Request) {
	var in admin.UpdatePasswordReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.admins.UpdatePassword(r.Context(), adminFromContext(r.Context()), in); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) listPermissions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"permissions": admin.AllPermissions(),
		"roles":       []admin.Role{admin.RoleOwner, admin.RoleAdmin},
	})
}

func (a *API) listLocations(w http.ResponseWriter, r *http.Request) {
	locations, err := a.locations.List(r.Context())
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
