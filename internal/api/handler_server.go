package api

import (
	"net/http"

	"github.com/spaceszone/vpn-server/internal/service"
)

func (a *API) listServers(w http.ResponseWriter, r *http.Request) {
	servers, err := a.services.Servers.List(r.Context(), adminFromContext(r.Context()))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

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

func (a *API) getServer(w http.ResponseWriter, r *http.Request) {
	srv, err := a.services.Servers.Get(r.Context(), adminFromContext(r.Context()), idParam(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, srv)
}

func (a *API) updateServer(w http.ResponseWriter, r *http.Request) {
	var in service.UpdateServerInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	srv, err := a.services.Servers.Update(r.Context(), adminFromContext(r.Context()), idParam(r), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, srv)
}

func (a *API) deleteServer(w http.ResponseWriter, r *http.Request) {
	if err := a.services.Servers.Delete(r.Context(), adminFromContext(r.Context()), idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}
