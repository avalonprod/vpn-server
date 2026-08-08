package api

import (
	"net/http"

	"github.com/spaceszone/vpn-server/internal/apperr"
)

func (a *API) vpnStatus(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	status, err := a.users.IntegrationStatus(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (a *API) listInbounds(w http.ResponseWriter, r *http.Request) {
	inbounds, err := a.users.Inbounds(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"inbounds": inbounds})
}

func (a *API) catalogEditor(w http.ResponseWriter, r *http.Request) bool {
	account := userFromContext(r.Context())

	if !account.EmailVerified {
		writeError(w, apperr.ErrEmailNotVerified)
		return false
	}
	if !account.Role.Staff() {
		writeError(w, apperr.ErrForbidden)
		return false
	}
	return true
}
