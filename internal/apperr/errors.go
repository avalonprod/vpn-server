package apperr

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound             = errors.New("not found")
	ErrUnauthorized         = errors.New("unauthorized")
	ErrEmailExists          = errors.New("a user with this email already exists")
	ErrInvalidCredentials   = errors.New("invalid email or password")
	ErrVerificationInvalid  = errors.New("confirmation code is invalid, expired or already used")
	ErrRefreshInvalid       = errors.New("refresh token is invalid or expired")
	ErrForbidden            = errors.New("not enough permissions")
	ErrEmailNotVerified     = errors.New("email is not verified, confirm it via the link we sent you")
	ErrInviteInvalid        = errors.New("invite is invalid or expired")
	ErrPasswordResetInvalid = errors.New("password reset link is invalid, expired or already used")
	ErrNoSeats              = errors.New("no seats left in the organization or it is not active")
	ErrSubscriptionNotReady = errors.New("subscription is not ready yet, try again in a minute")
	ErrIntegrationDisabled  = errors.New("vpn integration is disabled: set REMNAWAVE_URL and REMNAWAVE_TOKEN")
	ErrProbesDisabled       = errors.New("health probe reporting is disabled: set PROBE_TOKEN")
	ErrSubscriptionRequired = errors.New("an active subscription is required, choose a plan first")
	ErrAlreadySubscribed    = errors.New("subscription is already active, change the plan instead")
	ErrCryptoDisabled       = errors.New("crypto payments are disabled: set NOWPAYMENTS_API_KEY and NOWPAYMENTS_IPN_SECRET")
	ErrCardUnavailable      = errors.New("paying by card is not configured: set CLOUDPAYMENTS_PUBLIC_ID, CLOUDPAYMENTS_API_SECRET and CARD_TOKEN_SECRET")
	ErrPaymentProviderDown  = errors.New("payment provider is unavailable, try again in a minute")
	ErrPaymentInProgress    = errors.New("another payment for this invoice is being created, refresh in a moment")
	ErrPaymentUnderReview   = errors.New("your payment is being checked by us, do not send money again: we will finish it by hand")
	ErrBadSignature         = errors.New("callback signature does not match")
	ErrCardTokenMissing     = errors.New("the card was charged but the provider returned no token: turn on card token saving in the CloudPayments dashboard")
	ErrAutoRenewNeedsCard   = errors.New("attach a card first: there is nothing to charge automatically")
	ErrCardPaymentPending   = errors.New("this invoice already has a card payment in progress, finish it or wait a minute")
	ErrThreeDSInvalid       = errors.New("3-d secure result is invalid or already used")
)

type RowError struct {
	Index int    `json:"index"`
	Email string `json:"email,omitempty"`
	Error string `json:"error"`
}

type RowsError struct {
	Message string
	Rows    []RowError
}

func (e *RowsError) Error() string { return e.Message }

type SeatsError struct {
	Limit     int
	Used      int
	Requested int
}

func (e *SeatsError) Error() string {
	return fmt.Sprintf("no seats left: %d of %d taken, requested %d",
		e.Used, e.Limit, e.Requested)
}

func (e *SeatsError) Is(target error) bool { return target == ErrNoSeats }

type PaymentDeclinedError struct {
	Message    string
	ReasonCode int
}

func (e *PaymentDeclinedError) Error() string { return e.Message }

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
