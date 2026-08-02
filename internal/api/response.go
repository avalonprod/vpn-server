package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/spaceszone/vpn-server/internal/service"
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

func writeError(w http.ResponseWriter, err error) {
	var (
		validationErr *service.ValidationError
		tooManyErr    *service.TooManyRequestsError
	)

	switch {
	case errors.As(err, &validationErr):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: validationErr.Message})
	case errors.As(err, &tooManyErr):
		retryAfter := max(int(tooManyErr.RetryAfter.Round(time.Second).Seconds()), 1)
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":       tooManyErr.Message,
			"retry_after": retryAfter,
		})
	case errors.Is(err, service.ErrUnauthorized):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: service.ErrUnauthorized.Error()})
	case errors.Is(err, service.ErrInvalidCredentials):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: service.ErrInvalidCredentials.Error()})
	case errors.Is(err, service.ErrForbidden):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: "not enough permissions"})
	case errors.Is(err, service.ErrEmailNotVerified):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: service.ErrEmailNotVerified.Error()})
	case errors.Is(err, service.ErrPasswordNotSet):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: service.ErrPasswordNotSet.Error()})
	case errors.Is(err, service.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorResponse{Error: service.ErrNotFound.Error()})
	case errors.Is(err, service.ErrEmailExists):
		writeJSON(w, http.StatusConflict, errorResponse{Error: service.ErrEmailExists.Error()})
	case errors.Is(err, service.ErrAlreadyActivated):
		writeJSON(w, http.StatusConflict, errorResponse{Error: service.ErrAlreadyActivated.Error()})
	case errors.Is(err, service.ErrInviteInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: service.ErrInviteInvalid.Error()})
	case errors.Is(err, service.ErrActivationInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: service.ErrActivationInvalid.Error()})
	default:
		slog.Error("unhandled error", "error", err)
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal server error"})
	}
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return &service.ValidationError{Message: "invalid json body: " + err.Error()}
	}
	return nil
}

func idParam(r *http.Request) string {
	return chi.URLParam(r, "id")
}
