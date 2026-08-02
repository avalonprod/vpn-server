package api

import (
	"net/http"

	"github.com/spaceszone/vpn-server/internal/service"
)

func (a *API) listAdmins(w http.ResponseWriter, r *http.Request) {
	admins, err := a.services.Admins.List(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admins": admins})
}

func (a *API) createInvite(w http.ResponseWriter, r *http.Request) {
	var in service.CreateInviteInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.services.Admins.CreateInvite(r.Context(), adminFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (a *API) listInvites(w http.ResponseWriter, r *http.Request) {
	invites, err := a.services.Admins.ListInvites(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

func (a *API) revokeInvite(w http.ResponseWriter, r *http.Request) {
	if err := a.services.Admins.RevokeInvite(r.Context(), adminFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) updateAdminPermissions(w http.ResponseWriter, r *http.Request) {
	var in service.UpdatePermissionsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	admin, err := a.services.Admins.UpdatePermissions(r.Context(), adminFromContext(r.Context()), idParam(r), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, admin)
}

func (a *API) deleteAdmin(w http.ResponseWriter, r *http.Request) {
	if err := a.services.Admins.Delete(r.Context(), adminFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
