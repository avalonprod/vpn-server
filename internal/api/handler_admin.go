package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/admin"
)

func (a *API) listAdmins(w http.ResponseWriter, r *http.Request) {
	admins, err := a.admins.List(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admins": admin.AdminResponses(admins)})
}

func (a *API) updateAdminPermissions(w http.ResponseWriter, r *http.Request) {
	var in admin.UpdatePermissionsReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	updated, err := a.admins.UpdatePermissions(r.Context(), adminFromContext(r.Context()), idParam(r), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.Response())
}

func (a *API) deleteAdmin(w http.ResponseWriter, r *http.Request) {
	if err := a.admins.Delete(r.Context(), adminFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) createInvite(w http.ResponseWriter, r *http.Request) {
	var in admin.CreateInviteReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	invite, err := a.admins.CreateInvite(r.Context(), adminFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invite": invite})
}

func (a *API) listInvites(w http.ResponseWriter, r *http.Request) {
	invites, err := a.admins.ListInvites(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (a *API) revokeInvite(w http.ResponseWriter, r *http.Request) {
	if err := a.admins.RevokeInvite(r.Context(), adminFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) inviteInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.admins.InviteInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *API) acceptInvite(w http.ResponseWriter, r *http.Request) {
	var in admin.AcceptInviteReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	if err := a.admins.AcceptInvite(r.Context(), in); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) updateOrganization(w http.ResponseWriter, r *http.Request) {
	var in admin.UpdateOrganizationReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	org, err := a.admins.UpdateOrganization(r.Context(), adminFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func idParam(r *http.Request) string {
	return chi.URLParam(r, "id")
}
