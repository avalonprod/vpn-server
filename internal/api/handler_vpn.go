package api

import "net/http"

func (a *API) vpnStatus(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	status, err := a.users.IntegrationStatus(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
