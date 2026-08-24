package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
)

type errorResponse struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)

	if body == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Error("write response failed", "error", err)
	}
}

func writeTooManyRequests(w http.ResponseWriter, retryAfter time.Duration) {
	seconds := max(int(retryAfter.Round(time.Second).Seconds()), 1)

	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{
		"error":       "too many requests, slow down",
		"retry_after": seconds,
	})
}

func writeError(w http.ResponseWriter, err error) {
	var (
		validationErr *apperr.ValidationError
		tooManyErr    *apperr.TooManyRequestsError
		rowsErr       *apperr.RowsError
		seatsErr      *apperr.SeatsError
		declinedErr   *apperr.PaymentDeclinedError
	)

	switch {
	case errors.As(err, &declinedErr):
		writeJSON(w, http.StatusPaymentRequired, map[string]any{
			"error":       declinedErr.Message,
			"declined":    true,
			"reason_code": declinedErr.ReasonCode,
		})
	case errors.As(err, &rowsErr):
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": rowsErr.Message,
			"rows":  rowsErr.Rows,
		})
	case errors.As(err, &seatsErr):
		writeJSON(w, http.StatusConflict, errorResponse{Error: seatsErr.Error()})
	case errors.As(err, &validationErr):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: validationErr.Message})
	case errors.As(err, &tooManyErr):
		retryAfter := max(int(tooManyErr.RetryAfter.Round(time.Second).Seconds()), 1)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":       tooManyErr.Message,
			"retry_after": retryAfter,
		})
	case errors.Is(err, apperr.ErrBadSignature):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: apperr.ErrBadSignature.Error()})
	case errors.Is(err, apperr.ErrUnauthorized):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: apperr.ErrUnauthorized.Error()})
	case errors.Is(err, apperr.ErrRefreshInvalid):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: apperr.ErrRefreshInvalid.Error()})
	case errors.Is(err, apperr.ErrInvalidCredentials):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: apperr.ErrInvalidCredentials.Error()})
	case errors.Is(err, apperr.ErrSubscriptionRequired):
		writeJSON(w, http.StatusPaymentRequired, errorResponse{Error: apperr.ErrSubscriptionRequired.Error()})
	case errors.Is(err, apperr.ErrAlreadySubscribed):
		writeJSON(w, http.StatusConflict, errorResponse{Error: apperr.ErrAlreadySubscribed.Error()})
	case errors.Is(err, apperr.ErrForbidden):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: apperr.ErrForbidden.Error()})
	case errors.Is(err, apperr.ErrEmailNotVerified):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: apperr.ErrEmailNotVerified.Error()})
	case errors.Is(err, apperr.ErrInviteInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: apperr.ErrInviteInvalid.Error()})
	case errors.Is(err, apperr.ErrPasswordResetInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: apperr.ErrPasswordResetInvalid.Error()})
	case errors.Is(err, apperr.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorResponse{Error: apperr.ErrNotFound.Error()})
	case errors.Is(err, apperr.ErrEmailExists):
		writeJSON(w, http.StatusConflict, errorResponse{Error: apperr.ErrEmailExists.Error()})
	case errors.Is(err, apperr.ErrPaymentInProgress):
		writeJSON(w, http.StatusConflict, errorResponse{Error: apperr.ErrPaymentInProgress.Error()})
	case errors.Is(err, apperr.ErrPaymentUnderReview):
		writeJSON(w, http.StatusConflict, errorResponse{Error: apperr.ErrPaymentUnderReview.Error()})
	case errors.Is(err, apperr.ErrCardPaymentPending):
		writeJSON(w, http.StatusConflict, errorResponse{Error: apperr.ErrCardPaymentPending.Error()})
	case errors.Is(err, apperr.ErrAutoRenewNeedsCard):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: apperr.ErrAutoRenewNeedsCard.Error()})
	case errors.Is(err, apperr.ErrThreeDSInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: apperr.ErrThreeDSInvalid.Error()})
	case errors.Is(err, apperr.ErrCardTokenMissing):
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrCardTokenMissing.Error()})
	case errors.Is(err, apperr.ErrCardUnavailable):
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrCardUnavailable.Error()})
	case errors.Is(err, apperr.ErrCryptoDisabled):
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrCryptoDisabled.Error()})
	case errors.Is(err, apperr.ErrPaymentProviderDown):
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrPaymentProviderDown.Error()})
	case errors.Is(err, apperr.ErrIntegrationDisabled):
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrIntegrationDisabled.Error()})
	case errors.Is(err, apperr.ErrProbesDisabled):
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrProbesDisabled.Error()})
	case errors.Is(err, apperr.ErrNoSeats):
		writeJSON(w, http.StatusConflict, errorResponse{Error: apperr.ErrNoSeats.Error()})
	case errors.Is(err, apperr.ErrSubscriptionNotReady):
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: apperr.ErrSubscriptionNotReady.Error()})
	case errors.Is(err, apperr.ErrVerificationInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: apperr.ErrVerificationInvalid.Error()})
	default:
		slog.Error("unhandled error", "error", err)
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal server error"})
	}
}

func writeLogError(message string, err error) {
	slog.Error(message, "error", err)
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return &apperr.ValidationError{Message: "invalid json body: " + err.Error()}
	}
	return nil
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return &apperr.ValidationError{Message: "invalid json body: " + err.Error()}
	}
	return nil
}
