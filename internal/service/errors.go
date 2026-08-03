package service

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound            = errors.New("not found")
	ErrUnauthorized        = errors.New("unauthorized")
	ErrEmailExists         = errors.New("email already in use")
	ErrInvalidCredentials  = errors.New("invalid email or password")
	ErrVerificationInvalid = errors.New("verification link is already used or expired")
	ErrAlreadyVerified     = errors.New("email is already verified")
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
