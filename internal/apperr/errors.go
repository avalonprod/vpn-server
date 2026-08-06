package apperr

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound             = errors.New("not found")
	ErrUnauthorized         = errors.New("unauthorized")
	ErrEmailExists          = errors.New("email already in use")
	ErrInvalidCredentials   = errors.New("invalid email or password")
	ErrVerificationInvalid  = errors.New("verification link is already used or expired")
	ErrRefreshInvalid       = errors.New("refresh token is invalid or expired")
	ErrForbidden            = errors.New("not enough permissions")
	ErrEmailNotVerified     = errors.New("email is not verified, confirm it via the link we sent you")
	ErrInviteInvalid        = errors.New("invite is invalid or expired")
	ErrNoSeats              = errors.New("no seats left in the organization or it is not active")
	ErrSubscriptionNotReady = errors.New("subscription is not ready yet, try again in a minute")
	ErrIntegrationDisabled  = errors.New("vpn integration is disabled: set REMNAWAVE_URL and REMNAWAVE_TOKEN")
	ErrEmailTaken           = errors.New("this email already belongs to another organization, use a different email address")
)

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

func Invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

type TooManyRequestsError struct {
	Message    string
	RetryAfter time.Duration
}

func (e *TooManyRequestsError) Error() string { return e.Message }
