package api

import (
	"net/http"

	"github.com/spaceszone/vpn-server/internal/service"
)

// GET /api/v1/servers
func (a *API) listServers(w http.ResponseWriter, r *http.Request) {
	servers, err := a.services.Servers.List(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

// POST /api/v1/servers
func (a *API) createServer(w http.ResponseWriter, r *http.Request) {
	var in service.CreateServerInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	srv, err := a.services.Servers.Create(r.Context(), adminFromContext(r.Context()), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, srv)
}

// GET /api/v1/servers/{id}
func (a *API) getServer(w http.ResponseWriter, r *http.Request) {
	id, err := objectIDParam(r, "id")
	if err != nil {
		writeError(w, err)
		return
	}

	srv, err := a.services.Servers.Get(r.Context(), adminFromContext(r.Context()), id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, srv)
}

// PATCH /api/v1/servers/{id}
func (a *API) updateServer(w http.ResponseWriter, r *http.Request) {
	id, err := objectIDParam(r, "id")
	if err != nil {
		writeError(w, err)
		return
	}

	var in service.UpdateServerInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	srv, err := a.services.Servers.Update(r.Context(), adminFromContext(r.Context()), id, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, srv)
}

// DELETE /api/v1/servers/{id}
func (a *API) deleteServer(w http.ResponseWriter, r *http.Request) {
	id, err := objectIDParam(r, "id")
	if err != nil {
		writeError(w, err)
		return
	}

	if err := a.services.Servers.Delete(r.Context(), adminFromContext(r.Context()), id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
