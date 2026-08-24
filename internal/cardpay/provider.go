package cardpay

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	Name            = "cloudpayments"
	DefaultCurrency = "RUB"
	MaxNotifyBytes  = 64 << 10
)

var supported = []string{"RUB", "USD", "EUR", "GBP"}

func SupportedCurrency(code string) bool {
	for _, known := range supported {
		if strings.EqualFold(known, strings.TrimSpace(code)) {
			return true
		}
	}
	return false
}

func SupportedCurrencies() []string { return append([]string(nil), supported...) }

var (
	ErrUnavailable  = errors.New("cardpay: provider is unavailable")
	ErrRejected     = errors.New("cardpay: provider rejected the request")
	ErrNotFound     = errors.New("cardpay: transaction not found")
	ErrBadSignature = errors.New("cardpay: notification signature does not match")
)

type Status string

const (
	StatusAwaitingAuthentication Status = "AwaitingAuthentication"
	StatusAuthorized             Status = "Authorized"
	StatusCompleted              Status = "Completed"
	StatusCancelled              Status = "Cancelled"
	StatusDeclined               Status = "Declined"
)

func (s Status) Known() bool {
	switch s {
	case StatusAwaitingAuthentication, StatusAuthorized,
		StatusCompleted, StatusCancelled, StatusDeclined:
		return true
	}
	return false
}

func (s Status) Final() bool {
	switch s {
	case StatusCompleted, StatusCancelled, StatusDeclined:
		return true
	}
	return false
}

func (s Status) Paid() bool { return s == StatusCompleted }

type Card struct {
	Token    string
	Mask     string
	Type     string
	ExpMonth int
	ExpYear  int
}

type Transaction struct {
	ID                int64
	InvoiceID         string
	AccountID         string
	Status            Status
	Amount            string
	Currency          string
	OperationType     string
	ReasonCode        int
	Reason            string
	CardHolderMessage string
	AuthCode          string
	TestMode          bool
	Refunded          bool
	Card              Card
}

type Challenge struct {
	TransactionID int64
	AcsURL        string
	PaReq         string
	IFrameAllowed bool
}

type Result struct {
	Transaction *Transaction
	Challenge   *Challenge
}

func (r *Result) Pending() bool { return r != nil && r.Challenge != nil }

type Payer struct {
	Phone string
	Email string
}

type ChargeRequest struct {
	RequestID   string
	InvoiceID   string
	AccountID   string
	Description string
	AmountCents int64
	Currency    string
	Cryptogram  string
	CardHolder  string
	IPAddress   string
	Payer       Payer
	SaveCard    bool
	Hold        bool
}

type TokenRequest struct {
	RequestID   string
	InvoiceID   string
	AccountID   string
	Description string
	AmountCents int64
	Currency    string
	Token       string
	IPAddress   string
	Payer       Payer
	ByCustomer  bool
}

type Confirm3DSRequest struct {
	RequestID     string
	TransactionID int64
	PaRes         string
}

type Provider interface {
	Ping(ctx context.Context) error
	Charge(ctx context.Context, req ChargeRequest) (*Result, error)
	ChargeToken(ctx context.Context, req TokenRequest) (*Result, error)
	Complete3DS(ctx context.Context, req Confirm3DSRequest) (*Result, error)
	Void(ctx context.Context, requestID string, transactionID int64) error
	Transaction(ctx context.Context, transactionID int64) (*Transaction, error)
	FindByInvoice(ctx context.Context, invoiceID string) (*Transaction, error)
	VerifySignature(body []byte, signatures ...string) error
	ParseNotification(contentType string, body []byte) (*Notification, error)
}

func FormatCents(cents int64) string {
	if cents < 0 {
		cents = 0
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}
