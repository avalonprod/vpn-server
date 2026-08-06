package api

import (
	"net/http"
	"strconv"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
)

func (a *API) listActivity(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	query := r.URL.Query()

	page, err := intParam(query.Get("page"), "page")
	if err != nil {
		writeError(w, err)
		return
	}
	perPage, err := intParam(query.Get("per_page"), "per_page")
	if err != nil {
		writeError(w, err)
		return
	}

	result, err := a.activity.List(r.Context(), activity.ListParams{
		OrganizationID: account.OrganizationID,
		Query:          query.Get("q"),
		Type:           activity.Type(query.Get("type")),
		Page:           page,
		PerPage:        perPage,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// Пустой параметр означает «по умолчанию», а мусор — ошибку: молча показывать
// первую страницу вместо запрошенной значит врать пользователю.
func intParam(raw, name string) (int, error) {
	if raw == "" {
		return 0, nil
	}

	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, apperr.Invalid("%s must be a positive integer, got %q", name, raw)
	}
	return value, nil
}
