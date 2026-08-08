package api

import (
	"crypto/subtle"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/server"
)

func (a *API) listServers(w http.ResponseWriter, r *http.Request) {
	servers, err := a.servers.ListForClients(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (a *API) listAllServers(w http.ResponseWriter, r *http.Request) {
	if !a.catalogEditor(w, r) {
		return
	}

	servers, err := a.servers.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (a *API) upsertServer(w http.ResponseWriter, r *http.Request) {
	if !a.catalogEditor(w, r) {
		return
	}

	var in server.UpsertReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	saved, err := a.servers.Upsert(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *API) setServerStatus(w http.ResponseWriter, r *http.Request) {
	if !a.catalogEditor(w, r) {
		return
	}

	var in server.AdminStatusReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	updated, err := a.servers.SetAdminStatus(r.Context(), chi.URLParam(r, "code"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (a *API) deleteServer(w http.ResponseWriter, r *http.Request) {
	if !a.catalogEditor(w, r) {
		return
	}

	if err := a.servers.Delete(r.Context(), chi.URLParam(r, "code")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) probeTargets(w http.ResponseWriter, r *http.Request) {
	if !a.probeAuthorized(w, r) {
		return
	}

	targets, err := a.servers.Targets(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": targets})
}

func (a *API) probeReport(w http.ResponseWriter, r *http.Request) {
	if !a.probeAuthorized(w, r) {
		return
	}

	var in server.ReportReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	res, err := a.servers.SaveReport(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) probeAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if a.cfg.ProbeToken == "" {
		writeError(w, apperr.ErrProbesDisabled)
		return false
	}

	presented := r.Header.Get("X-Probe-Token")
	if subtle.ConstantTimeCompare([]byte(presented), []byte(a.cfg.ProbeToken)) != 1 {
		writeError(w, apperr.ErrUnauthorized)
		return false
	}
	return true
}
