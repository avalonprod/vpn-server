package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/user"
)

func (a *API) listPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := a.billing.Plans(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}

	out := make([]billing.PlanResponse, 0, len(plans))
	for i := range plans {
		out = append(out, plans[i].Response())
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": out})
}

func (a *API) getBilling(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	sub, invoice, err := a.billing.Overview(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}

	res := map[string]any{
		"required":        a.cfg.BillingRequired,
		"entitled":        false,
		"subscription":    nil,
		"plan":            nil,
		"open_invoice":    nil,
		"payment":         nil,
		"payment_methods": a.billing.Methods(),
	}
	if sub != nil {
		res["entitled"] = sub.Entitled(time.Now().UTC())
		res["subscription"] = sub.Response()

		plan, err := a.billing.PlanOf(r.Context(), sub.PlanID)
		if err != nil {
			writeError(w, err)
			return
		}
		if plan != nil {
			res["plan"] = plan.Response()
		}
	}
	if invoice != nil {
		res["open_invoice"] = invoice.Response(nil)

		charge, err := a.billing.ChargeFor(r.Context(), account.OrganizationID, invoice.ID)
		if err != nil && !errors.Is(err, apperr.ErrNotFound) {
			writeError(w, err)
			return
		}
		if charge != nil {
			res["payment"] = charge.Response()
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) createInvoicePayment(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	var in struct {
		Method billing.PaymentMethod `json:"method"`
	}
	if err := decodeOptionalJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	charge, err := a.billing.CreateCharge(r.Context(), account.OrganizationID,
		chi.URLParam(r, "id"), in.Method, actorOf(account))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"payment": charge.Response()})
}

func (a *API) getInvoicePayment(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	charge, err := a.billing.ChargeFor(r.Context(), account.OrganizationID, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payment": charge.Response()})
}

func (a *API) createSubscription(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	var in billing.SubscribeReq
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	sub, invoice, err := a.billing.Subscribe(r.Context(), account.OrganizationID, actorOf(account), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"subscription": sub.Response(),
		"invoice":      invoice.Response(nil),
	})
}

func (a *API) changePlan(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	var in struct {
		PlanID string `json:"plan_id"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	sub, err := a.billing.ChangePlan(r.Context(), account.OrganizationID, actorOf(account), in.PlanID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": sub.Response()})
}

func (a *API) cancelSubscription(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	sub, err := a.billing.Cancel(r.Context(), account.OrganizationID, actorOf(account))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": sub.Response()})
}

func (a *API) resumeSubscription(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	sub, err := a.billing.Resume(r.Context(), account.OrganizationID, actorOf(account))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": sub.Response()})
}

func (a *API) listBillingInvoices(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	invoices, err := a.billing.Invoices(r.Context(), account.OrganizationID, 50)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": invoices})
}

func (a *API) billingOwner(w http.ResponseWriter, r *http.Request) (*user.User, bool) {
	account := userFromContext(r.Context())

	if !account.EmailVerified {
		writeError(w, apperr.ErrEmailNotVerified)
		return nil, false
	}
	if account.Role != user.RoleOwner {
		writeError(w, apperr.ErrForbidden)
		return nil, false
	}
	return account, true
}

func actorOf(account *user.User) activity.Actor {
	return activity.Actor{ID: account.ID, Name: account.Name, Email: account.Email}
}

func (a *API) requireSubscription(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.cfg.BillingRequired {
			next(w, r)
			return
		}

		account := userFromContext(r.Context())
		entitled, err := a.billing.Entitled(r.Context(), account.OrganizationID)
		if err != nil {
			writeError(w, err)
			return
		}
		if !entitled {
			writeError(w, apperr.ErrSubscriptionRequired)
			return
		}
		next(w, r)
	}
}
