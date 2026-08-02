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

// GET /api/v1/auth/activate?token=... — кнопка «Активировать» из письма.
// Подтверждает почту и редиректит на страницу создания пароля,
// прокидывая тот же токен. При ошибке — на форму логина.
func (a *API) activate(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")

	if err := a.services.Auth.Activate(r.Context(), token); err != nil {
		reason := "activation_failed"
		if errors.Is(err, service.ErrActivationInvalid) {
			reason = "invalid_activation_token"
		} else {
			slog.Error("activation failed", "error", err)
		}
		redirectWithQuery(w, r, a.services.Auth.FrontendLoginURL(), map[string]string{"error": reason})
		return
	}

	redirectWithQuery(w, r, a.services.Auth.FrontendCreatePasswordURL(), map[string]string{"token": token})
}

type resendActivationRequest struct {
	Email string `json:"email"`
}

// POST /api/v1/auth/activation/resend — кнопка «Отправить ещё раз».
// Между отправками выдерживается пауза, иначе 429.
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

// GET /api/v1/auth/activation/{token} — данные для страницы создания пароля.
func (a *API) activationInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.services.Auth.ActivationInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// POST /api/v1/auth/set-password — фронтенд присылает пароль и токен из письма.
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

	// Дальше фронтенд ведёт пользователя на форму логина.
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "password_created",
		"login_url": a.services.Auth.FrontendLoginURL(),
	})
}

// redirectWithQuery добавляет параметры к адресу фронтенда и редиректит.
func redirectWithQuery(w http.ResponseWriter, r *http.Request, rawURL string, params map[string]string) {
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
