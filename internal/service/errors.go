package service

import (
	"errors"
	"fmt"
)

var (
	// ErrNotFound — объект не найден.
	ErrNotFound = errors.New("not found")
	// ErrForbidden — недостаточно прав.
	ErrForbidden = errors.New("forbidden")
	// ErrUnauthorized — отсутствует или невалиден токен.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrEmailExists — email уже занят.
	ErrEmailExists = errors.New("email already in use")
	// ErrInvalidCredentials — неверная пара email/пароль.
	ErrInvalidCredentials = errors.New("invalid email or password")
	// ErrInviteInvalid — приглашение не найдено, просрочено или уже принято.
	ErrInviteInvalid = errors.New("invite is invalid, expired or already accepted")
	// ErrActivationInvalid — ссылка активации не найдена или просрочена.
	ErrActivationInvalid = errors.New("activation link is invalid or expired")
	// ErrEmailNotVerified — почта ещё не подтверждена по ссылке из письма.
	ErrEmailNotVerified = errors.New("email is not verified")
	// ErrPasswordNotSet — пароль ещё не создан по ссылке из письма.
	ErrPasswordNotSet = errors.New("password is not set, use the link from the activation email")
)

// ValidationError — ошибка валидации входных данных.
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}
