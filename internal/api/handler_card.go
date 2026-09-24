package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/billing"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const (
	CardCallbackPath = "/api/v1/webhooks/cloudpayments"
	ThreeDSPath      = "/api/v1/billing/3ds"
)

func (a *API) cloudpaymentsNotification(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, cardpay.MaxNotifyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": billing.CheckRefused})
		return
	}
	if len(body) > cardpay.MaxNotifyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"code": billing.CheckRefused})
		return
	}

	signatures := []string{
		r.Header.Get("Content-HMAC"),
		r.Header.Get("X-Content-HMAC"),
	}

	code, err := a.billing.HandleCardNotification(r.Context(), chi.URLParam(r, "event"),
		r.Header.Get("Content-Type"), body, signatures)
	if err != nil {
		slog.Warn("cloudpayments notification was not applied",
			"event", chi.URLParam(r, "event"), "ip", clientIP(r), "error", err)
		if errors.Is(err, apperr.ErrBadSignature) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"code": billing.CheckRefused})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": billing.CheckRefused})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code})
}

func (a *API) complete3DS(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		a.finish3DS(w, r, "error")
		return
	}

	charge, err := a.billing.Complete3DS(r.Context(), chi.URLParam(r, "id"),
		r.PostFormValue("MD"), r.PostFormValue("PaRes"))
	if err != nil {
		var declinedErr *apperr.PaymentDeclinedError
		if errors.As(err, &declinedErr) {
			a.finish3DS(w, r, "declined")
			return
		}
		slog.Warn("3-d secure did not finish", "ip", clientIP(r), "error", err)
		a.finish3DS(w, r, "error")
		return
	}

	if charge.NeedsReview {
		a.finish3DS(w, r, "review")
		return
	}
	a.finish3DS(w, r, "success")
}

func (a *API) finish3DS(w http.ResponseWriter, r *http.Request, outcome string) {
	panelURL := a.cfg.FrontendURL
	returnToken := ""
	if tokens := r.URL.Query()["return_token"]; len(tokens) == 1 {
		returnToken = tokens[0]
	}
	organizationID, err := a.billing.ThreeDSOrganization(r.Context(), chi.URLParam(r, "id"), returnToken)
	if err == nil {
		panelURL, err = a.users.PanelURL(r.Context(), organizationID)
	}
	if err != nil {
		panelURL = a.cfg.FrontendURL
		if !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, storage.ErrInvalidID) {
			slog.Error("resolve 3-d secure panel failed", "error", err)
		}
	}
	target := panelURL + "/billing?payment=" + url.QueryEscape(outcome)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *API) listCards(w http.ResponseWriter, r *http.Request) {
	account := userFromContext(r.Context())

	cards, err := a.billing.Cards(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cardResponses(cards)})
}

func (a *API) attachCard(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	var in struct {
		Cryptogram string `json:"cryptogram"`
		CardHolder string `json:"cardholder"`
		Phone      string `json:"phone"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}

	charge, challenge, err := a.billing.AttachCard(r.Context(), account.OrganizationID,
		actorOf(account), billing.AttachCardReq{
			Cryptogram: in.Cryptogram,
			CardHolder: in.CardHolder,
			Phone:      in.Phone,
			IPAddress:  clientIP(r),
		})
	if err != nil {
		writeError(w, err)
		return
	}

	if challenge != nil {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"payment":  charge.Response(),
			"three_ds": a.billing.ThreeDSResponse(charge, challenge),
		})
		return
	}

	cards, err := a.billing.Cards(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"cards": cardResponses(cards)})
}

func (a *API) deleteCard(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	if err := a.billing.RemoveCard(r.Context(), account.OrganizationID,
		actorOf(account), chi.URLParam(r, "id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func (a *API) makeCardDefault(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	if _, err := a.billing.MakeCardDefault(r.Context(), account.OrganizationID,
		actorOf(account), chi.URLParam(r, "id")); err != nil {
		writeError(w, err)
		return
	}

	cards, err := a.billing.Cards(r.Context(), account.OrganizationID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cardResponses(cards)})
}

func (a *API) setAutoRenew(w http.ResponseWriter, r *http.Request) {
	account, ok := a.billingOwner(w, r)
	if !ok {
		return
	}

	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if in.Enabled == nil {
		writeError(w, apperr.Invalid("enabled is required: true or false"))
		return
	}

	sub, err := a.billing.SetAutoRenew(r.Context(), account.OrganizationID, actorOf(account), *in.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": sub.Response()})
}

func cardResponses(cards []billing.Card) []billing.CardResponse {
	now := time.Now().UTC()

	out := make([]billing.CardResponse, 0, len(cards))
	for i := range cards {
		out = append(out, cards[i].Response(now))
	}
	return out
}
