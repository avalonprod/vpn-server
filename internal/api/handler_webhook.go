package api

import (
	"io"
	"log/slog"
	"net/http"

	"github.com/spaceszone/vpn-server/internal/cryptopay"
)

const CallbackPath = "/api/v1/webhooks/nowpayments"

const signatureHeader = "x-nowpayments-sig"

func (a *API) nowpaymentsCallback(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, cryptopay.MaxIPNBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "cannot read the body"})
		return
	}
	if len(body) > cryptopay.MaxIPNBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "body is too large"})
		return
	}

	if err := a.billing.HandleCallback(r.Context(), body, r.Header.Get(signatureHeader)); err != nil {
		slog.Warn("nowpayments callback was not applied", "ip", clientIP(r), "error", err)
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
