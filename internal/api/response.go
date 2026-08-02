package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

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
	_ = json.NewEncoder(w).Encode(body)
}

// writeError переводит доменную ошибку в HTTP-ответ.
func writeError(w http.ResponseWriter, err error) {
	var (
		validationErr *service.ValidationError
		tooManyErr    *service.TooManyRequestsError
	)

	switch {
	case errors.As(err, &validationErr):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: validationErr.Message})
	case errors.As(err, &tooManyErr):
		retryAfter := int(tooManyErr.RetryAfter.Round(time.Second).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":       tooManyErr.Message,
			"retry_after": retryAfter,
		})
	case errors.Is(err, service.ErrAlreadyActivated):
		writeJSON(w, http.StatusConflict, errorResponse{Error: service.ErrAlreadyActivated.Error()})
	case errors.Is(err, service.ErrUnauthorized):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "unauthorized"})
	case errors.Is(err, service.ErrInvalidCredentials):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: service.ErrInvalidCredentials.Error()})
	case errors.Is(err, service.ErrForbidden):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: "not enough permissions"})
	case errors.Is(err, service.ErrNotFound):
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "not found"})
	case errors.Is(err, service.ErrEmailExists):
		writeJSON(w, http.StatusConflict, errorResponse{Error: service.ErrEmailExists.Error()})
	case errors.Is(err, service.ErrInviteInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: service.ErrInviteInvalid.Error()})
	case errors.Is(err, service.ErrActivationInvalid):
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: service.ErrActivationInvalid.Error()})
	case errors.Is(err, service.ErrEmailNotVerified):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: service.ErrEmailNotVerified.Error()})
	case errors.Is(err, service.ErrPasswordNotSet):
		writeJSON(w, http.StatusForbidden, errorResponse{Error: service.ErrPasswordNotSet.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "internal server error"})
	}
}

// decodeJSON читает тело запроса в dst.
func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return &service.ValidationError{Message: "invalid json body: " + err.Error()}
	}
	return nil
}

// objectIDParam читает ObjectID из URL.
func objectIDParam(r *http.Request, name string) (bson.ObjectID, error) {
	raw := chi.URLParam(r, name)
	id, err := bson.ObjectIDFromHex(raw)
	if err != nil {
		return bson.NilObjectID, &service.ValidationError{Message: "invalid id: " + raw}
	}
	return id, nil
}
