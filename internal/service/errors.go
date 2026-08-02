package service

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound           = errors.New("not found")
	ErrForbidden          = errors.New("forbidden")
	ErrUnauthorized       = errors.New("unauthorized")
	ErrEmailExists        = errors.New("email already in use")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInviteInvalid      = errors.New("invite is invalid, expired or already accepted")
	ErrActivationInvalid  = errors.New("activation link is invalid or expired")
	ErrEmailNotVerified   = errors.New("email is not verified")
	ErrPasswordNotSet     = errors.New("password is not set, use the link from the activation email")
	ErrAlreadyActivated   = errors.New("account is already activated")
)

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
