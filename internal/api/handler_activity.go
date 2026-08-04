package api

import (
	"net/http"
	"strconv"

	"github.com/spaceszone/vpn-server/internal/activity"
)

func (a *API) listActivity(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	query := r.URL.Query()

	page, err := a.activity.List(r.Context(), activity.ListParams{
		OrganizationID: account.OrganizationID,
		Query:          query.Get("q"),
		Type:           activity.Type(query.Get("type")),
		Page:           intParam(query.Get("page")),
		PerPage:        intParam(query.Get("per_page")),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func intParam(raw string) int {
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return value
}
