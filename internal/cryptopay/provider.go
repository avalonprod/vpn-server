package cryptopay

import (
	"context"
	"errors"
	"time"
)

const (
	Currency      = "usdttrc20"
	CurrencyName  = "USDT (TRC20)"
	Network       = "trx"
	PriceCurrency = "usd"
)

var (
	ErrUnavailable  = errors.New("cryptopay: provider is unavailable")
	ErrNotFound     = errors.New("cryptopay: payment not found")
	ErrBadSignature = errors.New("cryptopay: ipn signature does not match")
	ErrRejected     = errors.New("cryptopay: provider rejected the request")
)

type Status string

const (
	StatusWaiting       Status = "waiting"
	StatusConfirming    Status = "confirming"
	StatusConfirmed     Status = "confirmed"
	StatusSending       Status = "sending"
	StatusPartiallyPaid Status = "partially_paid"
	StatusFinished      Status = "finished"
	StatusFailed        Status = "failed"
	StatusRefunded      Status = "refunded"
	StatusExpired       Status = "expired"
)

func (s Status) Known() bool {
	switch s {
	case StatusWaiting, StatusConfirming, StatusConfirmed, StatusSending,
		StatusPartiallyPaid, StatusFinished, StatusFailed, StatusRefunded, StatusExpired:
		return true
	}
	return false
}

func (s Status) Final() bool {
	switch s {
	case StatusFinished, StatusPartiallyPaid, StatusFailed, StatusRefunded, StatusExpired:
		return true
	}
	return false
}

func (s Status) Paid() bool {
	return s == StatusFinished || s == StatusPartiallyPaid
}

type Charge struct {
	PaymentID       string
	ParentPaymentID string
	Status          Status
	PayAddress      string
	PayAmount       string
	PayCurrency     string
	ActuallyPaid    string
	PriceAmount     string
	PriceCurrency   string
	OrderID         string
	Network         string
	ExpiresAt       time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type ChargeRequest struct {
	OrderID     string
	Description string
	AmountCents int64
	CallbackURL string
}

type Limits struct {
	MinAmount      string
	FiatEquivalent string
}

type Provider interface {
	Ping(ctx context.Context) error
	CreateCharge(ctx context.Context, req ChargeRequest) (*Charge, error)
	Charge(ctx context.Context, paymentID string) (*Charge, error)
	Limits(ctx context.Context) (Limits, error)
	VerifySignature(body []byte, signature string) error
	ParseCharge(body []byte) (*Charge, error)
}
