package api

import (
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/user"
)

func intParam(raw, name string) (int, error) {
	if raw == "" {
		return 0, nil
	}

	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, apperr.Invalid("%s must be a positive integer, got %q", name, raw)
	}
	return value, nil
}

func (a *API) listUsers(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	page, err := intParam(query.Get("page"), "page")
	if err != nil {
		writeError(w, err)
		return
	}
	perPage, err := intParam(query.Get("per_page"), "per_page")
	if err != nil {
		writeError(w, err)
		return
	}

	result, err := a.users.List(r.Context(), userFromContext(r.Context()), user.ListParams{
		Query:   query.Get("q"),
		Role:    user.Role(query.Get("role")),
		Page:    page,
		PerPage: perPage,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request) {
	var in user.CreateUserReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	created, err := a.users.Create(r.Context(), userFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": created.Response()})
}

func (a *API) importUsers(w http.ResponseWriter, r *http.Request) {
	var in user.ImportReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	result, err := a.users.Import(r.Context(), userFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (a *API) getUser(w http.ResponseWriter, r *http.Request) {
	found, err := a.users.Get(r.Context(), userFromContext(r.Context()), idParam(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, found.Response())
}

func (a *API) updateUser(w http.ResponseWriter, r *http.Request) {
	var in user.UpdateUserReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	updated, err := a.users.Update(r.Context(), userFromContext(r.Context()), idParam(r), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.Response())
}

func (a *API) changeUserRole(w http.ResponseWriter, r *http.Request) {
	var in user.ChangeRoleReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	updated, err := a.users.ChangeRole(r.Context(), userFromContext(r.Context()), idParam(r), in.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.Response())
}

func (a *API) deleteUser(w http.ResponseWriter, r *http.Request) {
	if err := a.users.Remove(r.Context(), userFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) resendUserInvite(w http.ResponseWriter, r *http.Request) {
	if err := a.users.ResendInvite(r.Context(), userFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) inviteInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.users.InviteInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var in user.AcceptInviteReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.users.AcceptInvite(r.Context(), in); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) updateOrganization(w http.ResponseWriter, r *http.Request) {
	var in user.UpdateOrganizationReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	org, err := a.users.UpdateOrganization(r.Context(), userFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (a *API) subscription(w http.ResponseWriter, r *http.Request) {
	sub, err := a.users.Subscription(r.Context(), chi.URLParam(r, "token"), r.UserAgent())
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", sub.ContentType)
	w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(sub.ProfileTitle)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(sub.Body); err != nil {
		slog.Error("write subscription failed", "error", err)
	}
}

func (a *API) connectPage(w http.ResponseWriter, r *http.Request) {
	page, err := a.users.ConnectPage(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)

	if _, err := io.WriteString(w, page); err != nil {
		slog.Error("write connect page failed", "error", err)
	}
}

func (a *API) connection(w http.ResponseWriter, r *http.Request) {
	info, err := a.users.ConnectionByToken(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) myConnection(w http.ResponseWriter, r *http.Request) {
	info, err := a.users.Connection(r.Context(), userFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func idParam(r *http.Request) string { return chi.URLParam(r, "id") }
