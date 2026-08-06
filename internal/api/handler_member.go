package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/admin"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/member"
)

func (a *API) listMembers(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	if !account.Can(admin.PermissionManageUsers) {
		writeError(w, apperr.ErrForbidden)
		return
	}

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

	result, err := a.members.List(r.Context(), account.OrganizationID, member.ListParams{
		Query:   query.Get("q"),
		Status:  member.Status(query.Get("status")),
		Page:    page,
		PerPage: perPage,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *API) createMember(w http.ResponseWriter, r *http.Request) {
	account, ok := a.memberManager(w, r)
	if !ok {
		return
	}

	var in member.CreateReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	created, err := a.members.Create(r.Context(), account.OrganizationID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"member": created.Response()})
}

func (a *API) getMember(w http.ResponseWriter, r *http.Request) {
	account := adminFromContext(r.Context())
	if !account.Can(admin.PermissionManageUsers) {
		writeError(w, apperr.ErrForbidden)
		return
	}

	found, err := a.members.Get(r.Context(), account.OrganizationID, idParam(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, found.Response())
}

func (a *API) updateMember(w http.ResponseWriter, r *http.Request) {
	account, ok := a.memberManager(w, r)
	if !ok {
		return
	}

	var in member.UpdateReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	updated, err := a.members.Update(r.Context(), account.OrganizationID, idParam(r), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.Response())
}

func (a *API) deleteMember(w http.ResponseWriter, r *http.Request) {
	account, ok := a.memberManager(w, r)
	if !ok {
		return
	}

	if err := a.members.Remove(r.Context(), account.OrganizationID, idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) resendMemberInvite(w http.ResponseWriter, r *http.Request) {
	account, ok := a.memberManager(w, r)
	if !ok {
		return
	}

	if err := a.members.ResendInvite(r.Context(), account.OrganizationID, idParam(r)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) rotateMemberSubscription(w http.ResponseWriter, r *http.Request) {
	account, ok := a.memberManager(w, r)
	if !ok {
		return
	}

	updated, err := a.members.RotateSubToken(r.Context(), account.OrganizationID, idParam(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.Response())
}

// joinMember — переход по одноразовой ссылке из письма. Без авторизации:
// токен и есть доказательство.
func (a *API) joinMember(w http.ResponseWriter, r *http.Request) {
	info, err := a.members.Join(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// subscription отдаёт конфигурацию клиенту VPN. Заголовки источника не
// пробрасываются: наружу не должно уходить ничего, что выдаёт панель.
func (a *API) subscription(w http.ResponseWriter, r *http.Request) {
	sub, err := a.members.Subscription(r.Context(), chi.URLParam(r, "token"), r.UserAgent())
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", sub.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(sub.Body); err != nil {
		writeLogError("write subscription failed", err)
	}
}

// memberManager проверяет право управлять сотрудниками и подтверждённую почту:
// изменения, доходящие до панели, требуют и того, и другого.
func (a *API) memberManager(w http.ResponseWriter, r *http.Request) (*admin.Admin, bool) {
	account := adminFromContext(r.Context())

	if !account.EmailVerified {
		writeError(w, apperr.ErrEmailNotVerified)
		return nil, false
	}
	if !account.Can(admin.PermissionManageUsers) {
		writeError(w, apperr.ErrForbidden)
		return nil, false
	}
	return account, true
}
