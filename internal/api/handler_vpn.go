package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/location"
)

type organizationLocationsReq struct {
	Locations []string `json:"locations"`
}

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

func (a *API) listAllLocations(w http.ResponseWriter, r *http.Request) {
	locations, err := a.users.ListLocations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"locations": locations})
}

func (a *API) upsertLocation(w http.ResponseWriter, r *http.Request) {
	if !a.catalogEditor(w, r) {
		return
	}

	var in location.UpsertReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	saved, err := a.users.UpsertLocation(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *API) deleteLocation(w http.ResponseWriter, r *http.Request) {
	if !a.catalogEditor(w, r) {
		return
	}

	if err := a.users.DeleteLocation(r.Context(), chi.URLParam(r, "code")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) setOrganizationLocations(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())
	if !account.Role.Staff() {
		writeError(w, apperr.ErrForbidden)
		return
	}
	if !account.EmailVerified {
		writeError(w, apperr.ErrEmailNotVerified)
		return
	}

	var in organizationLocationsReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	org, err := a.users.SetOrganizationLocations(r.Context(), account.OrganizationID, in.Locations)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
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
