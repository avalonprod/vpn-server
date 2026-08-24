package cardpay

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

type Fake struct {
	mu           sync.Mutex
	transactions map[int64]*Transaction
	charges      []ChargeRequest
	tokenCharges []TokenRequest
	voided       []int64
	silent       map[int64]bool
	sequence     int64
	secret       string

	Unavailable   bool
	Require3DS    bool
	DeclineWith   int
	DeclineReason string
	Token         string
}

func NewFake(secret string) *Fake {
	return &Fake{
		transactions: map[int64]*Transaction{},
		silent:       map[int64]bool{},
		secret:       secret,
		Token:        "tk_fake000000000000000000000000",
	}
}

func (f *Fake) GoSilentOn(transactionID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.silent[transactionID] = true
}

func (f *Fake) Ping(context.Context) error {
	if f.Unavailable {
		return ErrUnavailable
	}
	return nil
}

func (f *Fake) Charge(_ context.Context, req ChargeRequest) (*Result, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}
	if err := checkAmount(req.AmountCents, req.Currency); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Cryptogram) == "" {
		return nil, fmt.Errorf("cardpay: cryptogram is required")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.charges = append(f.charges, req)
	return f.settle(req.InvoiceID, req.AccountID, req.AmountCents, req.Currency, req.SaveCard, req.Hold)
}

func (f *Fake) ChargeToken(_ context.Context, req TokenRequest) (*Result, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}
	if err := checkAmount(req.AmountCents, req.Currency); err != nil {
		return nil, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.tokenCharges = append(f.tokenCharges, req)
	return f.settle(req.InvoiceID, req.AccountID, req.AmountCents, req.Currency, false, false)
}

func (f *Fake) settle(invoiceID, accountID string, cents int64, currency string,
	saveCard, hold bool) (*Result, error) {

	f.sequence++
	id := 890000000 + f.sequence

	transaction := &Transaction{
		ID:            id,
		InvoiceID:     invoiceID,
		AccountID:     accountID,
		Status:        StatusCompleted,
		Amount:        FormatCents(cents),
		Currency:      strings.ToUpper(currency),
		OperationType: "Payment",
		Reason:        "Approved",
		TestMode:      true,
		Card: Card{
			Mask:     "424242••••••4242",
			Type:     "Visa",
			ExpMonth: 12,
			ExpYear:  2030,
		},
	}
	if hold {
		transaction.Status = StatusAuthorized
	}
	if saveCard || hold {
		transaction.Card.Token = f.Token
	}
	if f.DeclineWith != 0 {
		transaction.Status = StatusDeclined
		transaction.ReasonCode = f.DeclineWith
		transaction.Reason = f.DeclineReason
		transaction.CardHolderMessage = "Недостаточно средств на карте"
		transaction.Card.Token = ""
	}
	f.transactions[id] = transaction

	if f.Require3DS {
		transaction.Status = StatusAwaitingAuthentication
		return &Result{Challenge: &Challenge{
			TransactionID: id,
			AcsURL:        "https://acs.example.test/auth",
			PaReq:         "fake-pareq",
			IFrameAllowed: true,
		}}, nil
	}

	copied := *transaction
	return &Result{Transaction: &copied}, nil
}

func (f *Fake) Complete3DS(_ context.Context, req Confirm3DSRequest) (*Result, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	transaction, ok := f.transactions[req.TransactionID]
	if !ok {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(req.PaRes) == "" {
		return nil, fmt.Errorf("cardpay: pares is required")
	}

	transaction.Status = StatusCompleted
	if f.DeclineWith != 0 {
		transaction.Status = StatusDeclined
		transaction.ReasonCode = f.DeclineWith
	}

	copied := *transaction
	return &Result{Transaction: &copied}, nil
}

func (f *Fake) Void(_ context.Context, _ string, transactionID int64) error {
	if f.Unavailable {
		return ErrUnavailable
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	transaction, ok := f.transactions[transactionID]
	if !ok {
		return ErrNotFound
	}
	transaction.Status = StatusCancelled
	f.voided = append(f.voided, transactionID)
	return nil
}

func (f *Fake) Transaction(_ context.Context, transactionID int64) (*Transaction, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.silent[transactionID] {
		return nil, ErrUnavailable
	}

	transaction, ok := f.transactions[transactionID]
	if !ok {
		return nil, ErrNotFound
	}
	copied := *transaction
	return &copied, nil
}

func (f *Fake) FindByInvoice(_ context.Context, invoiceID string) (*Transaction, error) {
	if f.Unavailable {
		return nil, ErrUnavailable
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	var found *Transaction
	for _, transaction := range f.transactions {
		if transaction.InvoiceID == invoiceID {
			copied := *transaction
			found = &copied
		}
	}
	if found == nil {
		return nil, ErrNotFound
	}
	return found, nil
}

func (f *Fake) VerifySignature(body []byte, signatures ...string) error {
	return verifySignature(f.secret, body, signatures...)
}

func (f *Fake) ParseNotification(contentType string, body []byte) (*Notification, error) {
	return ParseNotification(contentType, body)
}

func (f *Fake) Advance(transactionID int64, status Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	transaction, ok := f.transactions[transactionID]
	if !ok {
		return ErrNotFound
	}
	transaction.Status = status
	return nil
}

func (f *Fake) Charges() []ChargeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]ChargeRequest(nil), f.charges...)
}

func (f *Fake) TokenCharges() []TokenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]TokenRequest(nil), f.tokenCharges...)
}

func (f *Fake) Voided() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]int64(nil), f.voided...)
}

func (f *Fake) Sign(body []byte) string { return Sign(f.secret, body) }
