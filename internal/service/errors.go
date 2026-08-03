package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/spaceszone/vpn-server/internal/model"
)

var (
	ErrNotFound            = errors.New("not found")
	ErrForbidden           = errors.New("forbidden")
	ErrUnauthorized        = errors.New("unauthorized")
	ErrEmailExists         = errors.New("email already in use")
	ErrInvalidCredentials  = errors.New("invalid email or password")
	ErrInviteInvalid       = errors.New("invite is invalid, expired or already accepted")
	ErrVerificationInvalid = errors.New("verification link is already used or expired")
	ErrEmailNotVerified    = errors.New("email is not verified, confirm it via the link we sent you")
	ErrAlreadyVerified     = errors.New("email is already verified")
)

func requireVerifiedEmail(actor *model.Admin) error {
	if actor.EmailVerified {
		return nil
	}
	return ErrEmailNotVerified
}

type TooManyRequestsError struct {
	Message    string
	RetryAfter time.Duration
}

func (e *TooManyRequestsError) Error() string { return e.Message }

type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}
