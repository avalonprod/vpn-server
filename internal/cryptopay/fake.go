package cryptopay

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type Fake struct {
	mu        sync.Mutex
	charges   map[string]*Charge
	created   []ChargeRequest
	silent    map[string]bool
	sequence  int
	ipnSecret string

	Unavailable bool
	PayAmount   string
	Lifetime    time.Duration
}

func NewFake(ipnSecret string) *Fake {
	return &Fake{
		charges:   map[string]*Charge{},
		silent:    map[string]bool{},
		ipnSecret: ipnSecret,
		PayAmount: "49.02",
		Lifetime:  7 * 24 * time.Hour,
	}
}

func (f *Fake) GoSilentOn(paymentID string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.silent[paymentID] = true
}

func (f *Fake) Ping(context.Context) error {
	if f.Unavailable {
		return ErrUnavailable
	}
	return nil
}

func (f *Fake) Limits(context.Context) (Limits, error) {
	if f.Unavailable {
		return Limits{}, ErrUnavailable
	}
	return Limits{MinAmount: "1.5", FiatEquivalent: "1.5"}, nil
}

func (f *Fake) CreateCharge(_ context.Context, req ChargeRequest) (*Charge, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.sequence++
	now := time.Now().UTC()
	charge := &Charge{
		PaymentID:     fmt.Sprintf("%d", 5700000000+f.sequence),
		Status:        StatusWaiting,
		PayAddress:    fmt.Sprintf("TFake%08dAddress", f.sequence),
		PayAmount:     f.PayAmount,
		PayCurrency:   Currency,
		ActuallyPaid:  "0",
		PriceAmount:   FormatCents(req.AmountCents),
		PriceCurrency: PriceCurrency,
		OrderID:       req.OrderID,
		Network:       Network,
		ExpiresAt:     now.Add(f.Lifetime),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	f.charges[charge.PaymentID] = charge
	f.created = append(f.created, req)

	copied := *charge
	return &copied, nil
}

func (f *Fake) Charge(_ context.Context, paymentID string) (*Charge, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.silent[paymentID] {
		return nil, ErrUnavailable
	}

	charge, ok := f.charges[paymentID]
	if !ok {
		return nil, ErrNotFound
	}
	copied := *charge
	return &copied, nil
}

func (f *Fake) VerifySignature(body []byte, signature string) error {
	return verifySignature(f.ipnSecret, body, signature)
}

func (f *Fake) ParseCharge(body []byte) (*Charge, error) {
	remote := &Remote{ipnSecret: f.ipnSecret}
	return remote.ParseCharge(body)
}

func (f *Fake) Advance(paymentID string, status Status, actuallyPaid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	charge, ok := f.charges[paymentID]
	if !ok {
		return ErrNotFound
	}
	charge.Status = status
	charge.ActuallyPaid = actuallyPaid
	charge.UpdatedAt = time.Now().UTC()
	return nil
}

func (f *Fake) Created() []ChargeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]ChargeRequest(nil), f.created...)
}
