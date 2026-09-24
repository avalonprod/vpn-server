package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/user"
)

type verifyEmailRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type resendVerificationRequest struct {
	Email string `json:"email"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	var in user.SignUpUserReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.users.SignUp(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (a *API) verifyEmail(w http.ResponseWriter, r *http.Request) {
	var in verifyEmailRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.users.VerifyEmail(r.Context(), in.Email, in.Code); err != nil {
		if !errors.Is(err, apperr.ErrVerificationInvalid) {
			slog.Error("email verification failed", "error", err)
		}
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) resendVerification(w http.ResponseWriter, r *http.Request) {
	var in resendVerificationRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	status, err := a.users.ResendVerification(r.Context(), in.Email)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *API) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var in forgotPasswordRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if ok, retryAfter := a.limitKey(a.forgotByEmail, limiterKey(in.Email)); !ok {
		writeTooManyRequests(w, retryAfter)
		return
	}

	status, err := a.users.ForgotPassword(r.Context(), in.Email)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *API) passwordResetInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.users.PasswordResetInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) resetPassword(w http.ResponseWriter, r *http.Request) {
	var in user.ResetPasswordReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.users.ResetPassword(r.Context(), in); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var in user.SignInUserReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if ok, retryAfter := a.limitKey(a.loginByEmail, limiterKey(in.Email)); !ok {
		writeTooManyRequests(w, retryAfter)
		return
	}

	res, err := a.users.SignIn(r.Context(), in, sessionContext(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) listSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := a.users.Sessions(r.Context(), userFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (a *API) revokeSessions(w http.ResponseWriter, r *http.Request) {
	if err := a.users.LogoutAll(r.Context(), userFromContext(r.Context())); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func sessionContext(r *http.Request) user.SessionContext {
	const maxUserAgent = 200

	userAgent := r.UserAgent()
	if len(userAgent) > maxUserAgent {
		userAgent = userAgent[:maxUserAgent]
	}

	return user.SessionContext{UserAgent: userAgent, IP: clientIP(r)}
}

func (a *API) refresh(w http.ResponseWriter, r *http.Request) {
	var in refreshRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	pair, err := a.users.Refresh(r.Context(), in.RefreshToken)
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

	if err := a.users.Logout(r.Context(), in.RefreshToken); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	org, err := a.users.Organization(r.Context(), account)
	if err != nil {
		writeError(w, err)
		return
	}

	response := map[string]any{
		"user":         account.Response(),
		"organization": org,
		"verification": a.users.VerificationStatus(r.Context(), account),
	}
	if brand := a.users.ConfiguredBrandingFor(org); brand != nil {
		response["branding"] = brand
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *API) updateProfile(w http.ResponseWriter, r *http.Request) {
	var in user.UpdateProfileReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	account, err := a.users.UpdateProfile(r.Context(), userFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, account.Response())
}

func (a *API) updatePassword(w http.ResponseWriter, r *http.Request) {
	var in user.UpdatePasswordReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.users.UpdatePassword(r.Context(), userFromContext(r.Context()), in); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
