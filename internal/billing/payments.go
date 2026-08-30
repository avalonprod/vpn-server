package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const (
	chargeBatch  = 200
	chargeMaxAge = 8 * 24 * time.Hour
)

func (s *Service) CryptoEnabled() bool { return s.crypto != nil }

func (s *Service) Methods() []MethodResponse {
	crypto := MethodResponse{
		Method:       MethodCrypto,
		Available:    s.crypto != nil,
		Currency:     cryptopay.Currency,
		CurrencyName: cryptopay.CurrencyName,
		Network:      cryptopay.Network,
	}
	if s.crypto == nil {
		crypto.Reason = apperr.ErrCryptoDisabled.Error()
	}

	card := MethodResponse{
		Method:    MethodCard,
		Available: s.CardsEnabled(),
		Currency:  s.cfg.CardCurrency,
		PublicID:  s.cfg.CardPublicID,
	}
	if !card.Available {
		card.Reason = apperr.ErrCardUnavailable.Error()
	}

	return []MethodResponse{crypto, card}
}

func (s *Service) CreateCharge(ctx context.Context, orgID, invoiceID string,
	method PaymentMethod, actor activity.Actor) (*Charge, error) {

	invoice, err := s.invoiceOf(ctx, orgID, invoiceID)
	if err != nil {
		return nil, err
	}

	method, err = s.MethodFor(ctx, orgID, method)
	if err != nil {
		return nil, err
	}
	if method != MethodCrypto {
		return nil, apperr.Invalid("this is the crypto payment path, pay by card with PayByCard")
	}
	if s.crypto == nil {
		return nil, apperr.ErrCryptoDisabled
	}
	if invoice.Status != InvoiceOpen {
		return nil, apperr.Invalid("invoice is %s, there is nothing to pay", invoice.Status)
	}
	if err := s.expiredInvoice(invoice); err != nil {
		return nil, err
	}

	invoice, err = s.invoiceForMethod(ctx, invoice, MethodCrypto)
	if err != nil {
		return nil, err
	}

	if err := s.noChargeUnderReview(ctx, invoice.ID); err != nil {
		return nil, err
	}
	if charge, err := s.payableCharge(ctx, invoice); err != nil || charge != nil {
		return charge, err
	}

	paid, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return nil, err
	}
	remainder := invoice.AmountCents - paid
	if remainder <= 0 {
		if err := s.settle(ctx, invoice.ID); err != nil {
			return nil, err
		}
		return nil, apperr.Invalid("invoice is fully paid, it is being activated right now")
	}

	created, err := s.crypto.CreateCharge(ctx, cryptopay.ChargeRequest{
		OrderID:     invoice.ID,
		Description: s.chargeDescription(ctx, invoice),
		AmountCents: remainder,
		CallbackURL: s.cfg.CallbackURL,
	})
	if err != nil {
		return nil, providerError(err)
	}

	now := nowUTC()
	charge := &Charge{
		ID:                storage.NewID(),
		OrganizationID:    invoice.OrganizationID,
		InvoiceID:         invoice.ID,
		Provider:          ProviderNowPayments,
		ProviderPaymentID: created.PaymentID,
		Status:            created.Status,
		Address:           created.PayAddress,
		Amount:            created.PayAmount,
		Currency:          created.PayCurrency,
		Network:           created.Network,
		ActuallyPaid:      created.ActuallyPaid,
		PriceCents:        remainder,
		PriceCurrency:     invoice.Currency,
		Active:            true,
		ExpiresAt:         created.ExpiresAt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	err = s.store.CreateCharge(ctx, charge)
	if errors.Is(err, storage.ErrDuplicate) {
		return s.keepLosingCharge(ctx, invoice, charge)
	}
	if err != nil {
		slog.Error("crypto payment created at the provider but not stored, it will be restored from the callback",
			"invoice_id", invoice.ID, "payment_id", created.PaymentID, "error", err)
		return nil, err
	}

	if err := s.store.SetPaymentMethod(ctx, invoice.SubscriptionID, method, now); err != nil {
		return nil, err
	}

	s.record(ctx, invoice.OrganizationID, actor, activity.ActionBillingPaymentCreated,
		activity.TypeCreate, fmt.Sprintf("%s, %s %s", invoice.PlanID, charge.Amount, cryptopay.CurrencyName))
	slog.Info("crypto payment created", "organization_id", invoice.OrganizationID,
		"invoice_id", invoice.ID, "payment_id", charge.ProviderPaymentID, "amount_cents", remainder)
	return charge, nil
}

func (s *Service) keepLosingCharge(ctx context.Context, invoice *Invoice, charge *Charge) (*Charge, error) {
	charge.Active = false
	if err := s.store.CreateCharge(ctx, charge); err != nil && !errors.Is(err, storage.ErrDuplicate) {
		return nil, err
	}
	slog.Warn("two crypto payments were created at once, the second one is kept inactive",
		"invoice_id", invoice.ID, "payment_id", charge.ProviderPaymentID)

	winner, err := s.store.ActiveCharge(ctx, invoice.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrPaymentInProgress
	}
	return winner, err
}

func (s *Service) ChargeFor(ctx context.Context, orgID, invoiceID string) (*Charge, error) {
	invoice, err := s.invoiceOf(ctx, orgID, invoiceID)
	if err != nil {
		return nil, err
	}

	charge, err := s.store.LatestCharge(ctx, invoice.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return charge, nil
}

func (s *Service) MethodFor(ctx context.Context, orgID string, asked PaymentMethod) (PaymentMethod, error) {
	if asked == "" {
		sub, err := s.store.GetSubscription(ctx, orgID)
		if errors.Is(err, storage.ErrNotFound) {
			return "", apperr.ErrNotFound
		}
		if err != nil {
			return "", err
		}
		if !ValidMethod(sub.PaymentMethod) {
			return MethodCrypto, nil
		}
		return sub.PaymentMethod, nil
	}
	if !ValidMethod(asked) {
		return "", apperr.Invalid("method must be card or crypto")
	}
	return asked, nil
}

func (s *Service) noChargeUnderReview(ctx context.Context, invoiceID string) error {
	charge, err := s.store.ChargeUnderReview(ctx, invoiceID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	slog.Warn("a new payment was asked for while an earlier one waits for a human",
		"invoice_id", invoiceID, "charge_id", charge.ID, "reason", charge.ReviewReason)
	return apperr.ErrPaymentUnderReview
}

func (s *Service) invoiceOf(ctx context.Context, orgID, invoiceID string) (*Invoice, error) {
	invoice, err := s.store.GetInvoice(ctx, invoiceID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if invoice.OrganizationID != orgID {
		return nil, apperr.ErrNotFound
	}
	return invoice, nil
}

func (s *Service) payableCharge(ctx context.Context, invoice *Invoice) (*Charge, error) {
	charge, err := s.store.ActiveCharge(ctx, invoice.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	now := nowUTC()
	if !charge.Expired(now) {
		return charge, nil
	}

	if err := s.refreshCharge(ctx, charge); err != nil {
		slog.Warn("could not refresh an expired crypto payment, keeping it",
			"charge_id", charge.ID, "payment_id", charge.ProviderPaymentID, "error", err)
		return charge, nil
	}

	charge, err = s.store.ActiveCharge(ctx, invoice.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !charge.Expired(nowUTC()) {
		return charge, nil
	}
	return nil, s.store.DeactivateCharges(ctx, []string{invoice.ID}, nowUTC())
}

func (s *Service) refreshCharge(ctx context.Context, charge *Charge) error {
	update, err := s.crypto.Charge(ctx, charge.ProviderPaymentID)
	if errors.Is(err, cryptopay.ErrNotFound) {
		return s.abandonCharge(ctx, charge, "the provider does not know this payment any more")
	}
	if err != nil {
		if charge.CreatedAt.Before(nowUTC().Add(-chargeMaxAge)) {
			return s.abandonCharge(ctx, charge, "the provider has not answered about it for too long")
		}
		return err
	}
	return s.ApplyChargeUpdate(ctx, update)
}

func (s *Service) abandonCharge(ctx context.Context, charge *Charge, why string) error {
	slog.Error("crypto payment is closed without an answer from the provider",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"payment_id", charge.ProviderPaymentID, "reason", why)

	return s.store.SaveChargeUpdate(ctx, charge.ID, ChargeUpdate{
		Status:       cryptopay.StatusFailed,
		ActuallyPaid: charge.ActuallyPaid,
		Active:       false,
		Now:          nowUTC(),
	})
}

func (s *Service) HandleCallback(ctx context.Context, body []byte, signature string) error {
	if s.crypto == nil {
		return apperr.ErrCryptoDisabled
	}
	if err := s.crypto.VerifySignature(body, signature); err != nil {
		if errors.Is(err, cryptopay.ErrBadSignature) {
			return apperr.ErrBadSignature
		}
		return apperr.Invalid("callback body is not json: %s", err)
	}

	update, err := s.crypto.ParseCharge(body)
	if err != nil {
		return apperr.Invalid("callback body is not a payment: %s", err)
	}
	return s.ApplyChargeUpdate(ctx, update)
}

func (s *Service) ApplyChargeUpdate(ctx context.Context, update *cryptopay.Charge) error {
	charge, err := s.store.ChargeByPaymentID(ctx, ProviderNowPayments, update.PaymentID)
	if errors.Is(err, storage.ErrNotFound) {
		charge, err = s.adoptCharge(ctx, update)
	}
	if err != nil {
		return err
	}

	now := nowUTC()
	reason := reviewReason(charge, update)

	if err := s.store.SaveChargeUpdate(ctx, charge.ID, ChargeUpdate{
		Status:          update.Status,
		ParentPaymentID: update.ParentPaymentID,
		ActuallyPaid:    update.ActuallyPaid,
		Active:          charge.Active && reason == "" && !update.Status.Final(),
		NeedsReview:     reason != "",
		ReviewReason:    reason,
		ExpiresAt:       update.ExpiresAt,
		Now:             now,
	}); err != nil {
		return err
	}

	if reason != "" {
		slog.Error("crypto payment needs a human, nothing is credited",
			"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
			"payment_id", update.PaymentID, "status", update.Status, "reason", reason)
		return nil
	}
	if update.Status == cryptopay.StatusRefunded && charge.AppliedCents > 0 {
		refundID := "refund-" + charge.ProviderPaymentID
		if err := s.recordRefund(ctx, ProviderNowPayments, refundID, charge.InvoiceID,
			charge.OrganizationID, charge.PriceCurrency, charge.AppliedCents); err != nil {
			return err
		}
	}
	return s.creditCharge(ctx, charge, update)
}

func (s *Service) creditCharge(ctx context.Context, charge *Charge, update *cryptopay.Charge) error {
	if !update.Status.Paid() {
		slog.Info("crypto payment moved", "charge_id", charge.ID,
			"payment_id", update.PaymentID, "status", update.Status)
		return nil
	}

	credit, err := creditFor(charge, update)
	if err != nil {
		return err
	}
	if credit <= charge.AppliedCents {
		return nil
	}

	if err := s.ApplyPayment(ctx, PaymentEvent{
		Provider:          charge.Provider,
		ProviderPaymentID: charge.ProviderPaymentID,
		InvoiceID:         charge.InvoiceID,
		AmountCents:       credit,
		Currency:          charge.PriceCurrency,
	}); err != nil {
		return s.parkForeignPayment(ctx, charge.ID, charge.InvoiceID, err)
	}

	slog.Info("crypto payment credited", "charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"status", update.Status, "credited_cents", credit, "actually_paid", update.ActuallyPaid)
	return s.store.SetChargeApplied(ctx, charge.ID, credit)
}

func (s *Service) parkForeignPayment(ctx context.Context, chargeID, invoiceID string, cause error) error {
	if !errors.Is(cause, ErrPaymentOnAnotherInvoice) {
		return cause
	}

	slog.Error("the provider reports a payment we already know under another invoice, "+
		"nothing was credited: sort it out by hand",
		"charge_id", chargeID, "invoice_id", invoiceID, "error", cause)

	return s.store.MarkChargeForReview(ctx, chargeID,
		"this payment is already known under another invoice", nowUTC())
}

func (s *Service) settleReviewedCharges(ctx context.Context) error {
	charges, err := s.store.ListReviewedCharges(ctx, chargeBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range charges {
		if err := s.settleReviewed(ctx, &charges[i]); err != nil {
			failures = append(failures, fmt.Errorf("charge %s: %w", charges[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) settleReviewed(ctx context.Context, charge *Charge) error {
	update, err := s.crypto.Charge(ctx, charge.ProviderPaymentID)
	if err != nil {
		return err
	}

	slog.Warn("an operator approved this crypto payment by hand, crediting it now",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"payment_id", charge.ProviderPaymentID, "was", charge.ReviewReason)

	if err := s.creditCharge(ctx, charge, update); err != nil {
		return err
	}
	return s.store.ClearChargeReview(ctx, charge.ID, nowUTC())
}

func (s *Service) adoptCharge(ctx context.Context, update *cryptopay.Charge) (*Charge, error) {
	invoice, err := s.invoiceBehind(ctx, update)
	if err != nil {
		return nil, err
	}

	cents, err := centsOf(update.PriceAmount)
	if err != nil {
		return nil, fmt.Errorf("billing: payment %s: %w", update.PaymentID, err)
	}

	now := nowUTC()
	charge := &Charge{
		ID:                storage.NewID(),
		OrganizationID:    invoice.OrganizationID,
		InvoiceID:         invoice.ID,
		Provider:          ProviderNowPayments,
		ProviderPaymentID: update.PaymentID,
		ParentPaymentID:   update.ParentPaymentID,
		Status:            update.Status,
		Address:           update.PayAddress,
		Amount:            update.PayAmount,
		Currency:          update.PayCurrency,
		Network:           update.Network,
		ActuallyPaid:      update.ActuallyPaid,
		PriceCents:        cents,
		PriceCurrency:     invoice.Currency,
		Active:            false,
		ExpiresAt:         update.ExpiresAt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	err = s.store.CreateCharge(ctx, charge)
	if errors.Is(err, storage.ErrDuplicate) {
		return s.store.ChargeByPaymentID(ctx, ProviderNowPayments, update.PaymentID)
	}
	if err != nil {
		return nil, err
	}

	slog.Warn("crypto payment was missing in our database, restored from the provider",
		"invoice_id", invoice.ID, "payment_id", update.PaymentID, "status", update.Status)
	return charge, nil
}

func (s *Service) invoiceBehind(ctx context.Context, update *cryptopay.Charge) (*Invoice, error) {
	if update.OrderID != "" {
		invoice, err := s.store.GetInvoice(ctx, update.OrderID)
		if err == nil {
			return invoice, nil
		}
		if !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, storage.ErrInvalidID) {
			return nil, err
		}
	}

	if update.ParentPaymentID != "" {
		parent, err := s.store.ChargeByPaymentID(ctx, ProviderNowPayments, update.ParentPaymentID)
		if err == nil {
			return s.store.GetInvoice(ctx, parent.InvoiceID)
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
	}

	return nil, fmt.Errorf("billing: payment %s belongs to no invoice: order %q, parent payment %q",
		update.PaymentID, update.OrderID, update.ParentPaymentID)
}

func reviewReason(charge *Charge, update *cryptopay.Charge) string {
	switch {
	case !update.Status.Known():
		return fmt.Sprintf("unknown payment status %q", update.Status)
	case update.ParentPaymentID != "":
		return fmt.Sprintf("repeated deposit on top of payment %s", update.ParentPaymentID)
	case update.PayCurrency != "" && update.PayCurrency != cryptopay.Currency:
		return fmt.Sprintf("paid in %s instead of %s", update.PayCurrency, cryptopay.Currency)
	case update.OrderID != "" && update.OrderID != charge.InvoiceID:
		return fmt.Sprintf("order %s does not match invoice %s", update.OrderID, charge.InvoiceID)
	case update.PriceCurrency != "" && !strings.EqualFold(update.PriceCurrency, charge.PriceCurrency):
		return fmt.Sprintf("priced in %s instead of %s", update.PriceCurrency, charge.PriceCurrency)
	}

	if update.Status.Paid() {
		cents, err := centsOf(update.PriceAmount)
		if err != nil {
			return err.Error()
		}
		if cents != charge.PriceCents {
			return fmt.Sprintf("provider says %d cents, we asked for %d", cents, charge.PriceCents)
		}
	}
	return ""
}

func centsOf(amount string) (int64, error) {
	value, ok := new(big.Rat).SetString(strings.TrimSpace(amount))
	if !ok {
		return 0, fmt.Errorf("price %q is not a number", amount)
	}
	value.Mul(value, new(big.Rat).SetInt64(100))
	return roundRat(value), nil
}

func (s *Service) chargeDescription(ctx context.Context, invoice *Invoice) string {
	plan, err := s.store.Plan(ctx, invoice.PlanID)
	if err != nil || plan.Name == "" {
		return invoice.PlanID
	}
	return fmt.Sprintf("%s, %s", plan.Name, invoice.PeriodStart.Format("2006-01-02"))
}

func providerError(err error) error {
	if errors.Is(err, cryptopay.ErrRejected) {
		slog.Error("nowpayments refused to create a payment, check the api key, "+
			"the minimum amount and the currency", "error", err)
	}
	if errors.Is(err, cryptopay.ErrUnavailable) || errors.Is(err, cryptopay.ErrRejected) {
		return apperr.ErrPaymentProviderDown
	}
	return err
}

func (s *Service) RunCharges(ctx context.Context, interval time.Duration) {
	if s.crypto == nil {
		return
	}
	if interval <= 0 {
		interval = time.Minute
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	slog.Info("crypto payment poller started", "interval", interval)

	for {
		if err := s.PollCharges(ctx); err != nil && ctx.Err() == nil {
			slog.Error("crypto payment poll failed", "error", err)
		}

		select {
		case <-ctx.Done():
			slog.Info("crypto payment poller stopped")
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) PollCharges(ctx context.Context) error {
	if s.crypto == nil {
		return nil
	}

	now := nowUTC()

	stale, err := s.store.ExpireStaleCharges(ctx, now.Add(-chargeMaxAge), now)
	if err != nil {
		return err
	}
	for i := range stale {
		slog.Warn("crypto payment is too old to wait for, it is closed",
			"charge_id", stale[i].ID, "invoice_id", stale[i].InvoiceID,
			"payment_id", stale[i].ProviderPaymentID)
	}

	charges, err := s.store.ListPollableCharges(ctx, now.Add(-chargeMaxAge), chargeBatch)
	if err != nil {
		return err
	}

	var failures []error
	if err := s.settleReviewedCharges(ctx); err != nil {
		failures = append(failures, err)
	}

	for i := range charges {
		if err := s.refreshCharge(ctx, &charges[i]); err != nil {
			failures = append(failures, fmt.Errorf("charge %s: %w", charges[i].ID, err))
			if err := s.store.TouchCharge(ctx, charges[i].ID, nowUTC()); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
