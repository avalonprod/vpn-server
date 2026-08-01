package api

import (
	"net/http"

	"github.com/spaceszone/vpn-server/internal/service"
)

// GET /api/v1/admins — список админов организации.
func (a *API) listAdmins(w http.ResponseWriter, r *http.Request) {
	admins, err := a.services.Admins.List(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"admins": admins})
}

// POST /api/v1/admins/invites — пригласить нового админа.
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

// GET /api/v1/admins/invites — список приглашений.
func (a *API) listInvites(w http.ResponseWriter, r *http.Request) {
	invites, err := a.services.Admins.ListInvites(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

// DELETE /api/v1/admins/invites/{id} — отозвать приглашение.
func (a *API) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id, err := objectIDParam(r, "id")
	if err != nil {
		writeError(w, err)
		return
	}

	if err := a.services.Admins.RevokeInvite(r.Context(), adminFromContext(r.Context()), id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// PATCH /api/v1/admins/{id} — изменить доступы админа.
func (a *API) updateAdminPermissions(w http.ResponseWriter, r *http.Request) {
	id, err := objectIDParam(r, "id")
	if err != nil {
		writeError(w, err)
		return
	}

	var in service.UpdatePermissionsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	admin, err := a.services.Admins.UpdatePermissions(r.Context(), adminFromContext(r.Context()), id, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, admin)
}

// DELETE /api/v1/admins/{id} — удалить админа (нужен доступ delete_admins).
func (a *API) deleteAdmin(w http.ResponseWriter, r *http.Request) {
	id, err := objectIDParam(r, "id")
	if err != nil {
		writeError(w, err)
		return
	}

	if err := a.services.Admins.Delete(r.Context(), adminFromContext(r.Context()), id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
