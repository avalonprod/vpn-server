package api

import (
	"crypto/subtle"
	"net/http"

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
