package billing

import (
	"fmt"
	"math/big"
	"time"

	"github.com/spaceszone/vpn-server/internal/cryptopay"
)

const ProviderNowPayments = "nowpayments"

type Charge struct {
	ID             string
	OrganizationID string
	InvoiceID      string

	Provider          string
	ProviderPaymentID string
	ParentPaymentID   string
	Status            cryptopay.Status

	Address      string
	Amount       string
	Currency     string
	Network      string
	ActuallyPaid string

	PriceCents    int64
	PriceCurrency string
	AppliedCents  int64

	Active       bool
	NeedsReview  bool
	ReviewReason string

	ExpiresAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	CheckedAt time.Time
}

func (c *Charge) Expired(now time.Time) bool {
	return !c.ExpiresAt.IsZero() && now.After(c.ExpiresAt)
}

type ChargeResponse struct {
	ID              string     `json:"id"`
	Status          string     `json:"status"`
	PayAddress      string     `json:"pay_address"`
	PayAmount       string     `json:"pay_amount"`
	PayCurrency     string     `json:"pay_currency"`
	PayCurrencyName string     `json:"pay_currency_name"`
	Network         string     `json:"network"`
	AmountCents     int64      `json:"amount_cents"`
	Currency        string     `json:"currency"`
	ActuallyPaid    string     `json:"actually_paid"`
	CreditedCents   int64      `json:"credited_cents"`
	NeedsReview     bool       `json:"needs_review"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

func (c *Charge) Response() ChargeResponse {
	res := ChargeResponse{
		ID:              c.ID,
		Status:          string(c.Status),
		PayAddress:      c.Address,
		PayAmount:       c.Amount,
		PayCurrency:     c.Currency,
		PayCurrencyName: cryptopay.CurrencyName,
		Network:         c.Network,
		AmountCents:     c.PriceCents,
		Currency:        c.PriceCurrency,
		ActuallyPaid:    c.ActuallyPaid,
		CreditedCents:   c.AppliedCents,
		NeedsReview:     c.NeedsReview,
		CreatedAt:       c.CreatedAt,
	}
	if !c.ExpiresAt.IsZero() {
		expires := c.ExpiresAt
		res.ExpiresAt = &expires
	}
	return res
}

func creditFor(charge *Charge, update *cryptopay.Charge) (int64, error) {
	if update.Status == cryptopay.StatusFinished {
		return charge.PriceCents, nil
	}
	if update.Status != cryptopay.StatusPartiallyPaid {
		return 0, nil
	}

	paid, ok := new(big.Rat).SetString(update.ActuallyPaid)
	if !ok {
		return 0, fmt.Errorf("billing: charge %s: actually_paid %q is not a number",
			charge.ID, update.ActuallyPaid)
	}
	expected, ok := new(big.Rat).SetString(charge.Amount)
	if !ok || expected.Sign() <= 0 {
		return 0, fmt.Errorf("billing: charge %s: pay_amount %q is not a positive number",
			charge.ID, charge.Amount)
	}
	if paid.Sign() <= 0 {
		return 0, nil
	}

	share := new(big.Rat).Quo(paid, expected)
	share.Mul(share, new(big.Rat).SetInt64(charge.PriceCents))
	return roundRat(share), nil
}

func roundRat(value *big.Rat) int64 {
	half := big.NewRat(1, 2)
	rounded := new(big.Rat).Add(value, half)

	quotient := new(big.Int).Quo(rounded.Num(), rounded.Denom())
	if !quotient.IsInt64() {
		return 0
	}
	return quotient.Int64()
}
