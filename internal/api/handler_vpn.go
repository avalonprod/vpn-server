package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/location"
)

type organizationLocationsReq struct {
	Locations []string `json:"locations"`
}

// vpnStatus — одна ручка, отвечающая на вопрос «почему сотрудник заведён,
// а доступа нет». Смотреть в логи сервера для этого не нужно.
func (a *API) vpnStatus(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	if !account.Can(admin.PermissionManageUsers) {
		writeError(w, apperr.ErrForbidden)
		return
	}

	status, err := a.members.IntegrationStatus(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// listInbounds показывает точки входа, которые реально заведены в панели.
// По ним администратор заводит локации, не заглядывая в саму панель.
func (a *API) listInbounds(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	if !account.Can(admin.PermissionManageServers) {
		writeError(w, apperr.ErrForbidden)
		return
	}

	inbounds, err := a.members.Inbounds(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"inbounds": inbounds})
}

func (a *API) listAllLocations(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	if !account.Can(admin.PermissionManageServers) {
		writeError(w, apperr.ErrForbidden)
		return
	}

	locations, err := a.members.ListLocations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"locations": locations})
}

// upsertLocation заводит или правит локацию каталога. Каталог общий для всех
// организаций, поэтому меняет его только владелец.
func (a *API) upsertLocation(w http.ResponseWriter, r *http.Request) {
	if !a.catalogOwner(w, r) {
		return
	}

	var in location.UpsertReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	saved, err := a.members.UpsertLocation(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *API) deleteLocation(w http.ResponseWriter, r *http.Request) {
	if !a.catalogOwner(w, r) {
		return
	}

	if err := a.members.DeleteLocation(r.Context(), chi.URLParam(r, "code")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// setOrganizationLocations выбирает, какие локации доступны сотрудникам
// организации. Сверка пересоберёт сквад под новый набор.
func (a *API) setOrganizationLocations(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	if account.Role != admin.RoleOwner && !account.Can(admin.PermissionManageServers) {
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

	org, err := a.members.SetOrganizationLocations(r.Context(), account.OrganizationID, in.Locations)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (a *API) catalogOwner(w http.ResponseWriter, r *http.Request) bool {
	account := adminFromContext(r.Context())

	if !account.EmailVerified {
		writeError(w, apperr.ErrEmailNotVerified)
		return false
	}
	if account.Role != admin.RoleOwner {
		writeError(w, apperr.ErrForbidden)
		return false
	}
	return true
}
