package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

const (
	cardChargeBatch  = 200
	cardChargeMaxAge = 3 * 24 * time.Hour
	cardResolveAfter = 2 * time.Minute
	autoChargeLead   = 24 * time.Hour
	autoChargeTries  = 4
)

var autoChargeBackoff = []time.Duration{
	time.Hour,
	6 * time.Hour,
	24 * time.Hour,
	72 * time.Hour,
}

type CardPaymentReq struct {
	InvoiceID  string
	CardID     string
	Cryptogram string
	CardHolder string
	Phone      string
	SaveCard   bool
	IPAddress  string
}

func (s *Service) PayByCard(ctx context.Context, orgID string, actor activity.Actor,
	req CardPaymentReq) (*CardCharge, *cardpay.Challenge, error) {

	if err := s.requireCards(); err != nil {
		return nil, nil, err
	}

	invoice, err := s.invoiceOf(ctx, orgID, req.InvoiceID)
	if err != nil {
		return nil, nil, err
	}
	if invoice.Status != InvoiceOpen {
		return nil, nil, apperr.Invalid("invoice is %s, there is nothing to pay", invoice.Status)
	}
	if err := s.expiredInvoice(invoice); err != nil {
		return nil, nil, err
	}

	invoice, err = s.invoiceForMethod(ctx, invoice, MethodCard)
	if err != nil {
		return nil, nil, err
	}
	if err := s.noCardChargeUnderReview(ctx, invoice.ID); err != nil {
		return nil, nil, err
	}

	remainder, err := s.remainderOf(ctx, invoice)
	if err != nil {
		return nil, nil, err
	}

	card, err := s.cardFor(ctx, orgID, req)
	if err != nil {
		return nil, nil, err
	}

	charge, err := s.openCardCharge(ctx, invoice, card, remainder, ByCustomer, req.SaveCard, req.Phone)
	if err != nil {
		return nil, nil, err
	}
	if err := s.store.SetPaymentMethod(ctx, invoice.SubscriptionID, MethodCard, nowUTC()); err != nil {
		return nil, nil, err
	}

	result, err := s.runCardCharge(ctx, charge, card, invoice, actor.Email, req)
	if err != nil {
		return nil, nil, s.failCharge(ctx, charge, err)
	}

	if result.Pending() {
		if err := s.holdChallenge(ctx, charge, result.Challenge); err != nil {
			return nil, nil, err
		}
		slog.Info("card payment waits for 3-d secure", "charge_id", charge.ID,
			"invoice_id", invoice.ID, "transaction_id", result.Challenge.TransactionID)
		return charge, result.Challenge, nil
	}

	if err := s.applyCardTransaction(ctx, charge, result.Transaction); err != nil {
		return nil, nil, err
	}
	if result.Transaction.Status == cardpay.StatusDeclined {
		slog.Warn("card payment declined", "charge_id", charge.ID, "invoice_id", invoice.ID,
			"reason_code", result.Transaction.ReasonCode, "reason", result.Transaction.Reason)
		return charge, nil, declined(result.Transaction)
	}

	s.record(ctx, orgID, actor, activity.ActionBillingPaymentCreated, activity.TypeCreate,
		fmt.Sprintf("%s, %s %s", invoice.PlanID, cardpay.FormatCents(remainder), invoice.Currency))
	return s.reload(ctx, charge)
}

func (s *Service) remainderOf(ctx context.Context, invoice *Invoice) (int64, error) {
	paid, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return 0, err
	}

	remainder := invoice.AmountCents - paid
	if remainder > 0 {
		return remainder, nil
	}
	if err := s.settle(ctx, invoice.ID); err != nil {
		return 0, err
	}
	return 0, apperr.Invalid("invoice is fully paid, it is being activated right now")
}

func (s *Service) cardFor(ctx context.Context, orgID string, req CardPaymentReq) (*Card, error) {
	if req.CardID != "" {
		card, err := s.store.CardByID(ctx, orgID, req.CardID)
		if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
			return nil, apperr.ErrNotFound
		}
		return card, err
	}
	if strings.TrimSpace(req.Cryptogram) != "" {
		return nil, nil
	}

	card, err := s.defaultCard(ctx, orgID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.Invalid("send a cryptogram built with checkout.js or card_id of a saved card")
	}
	return card, err
}

func (s *Service) openCardCharge(ctx context.Context, invoice *Invoice, card *Card,
	amount int64, initiator CardInitiator, saveCard bool, phone string) (*CardCharge, error) {

	sealedPhone, err := s.vault.Seal(strings.TrimSpace(phone))
	if err != nil {
		return nil, err
	}

	now := nowUTC()
	charge := &CardCharge{
		ID:             storage.NewID(),
		OrganizationID: invoice.OrganizationID,
		InvoiceID:      invoice.ID,
		Provider:       ProviderCloudPayments,
		Purpose:        PurposePayment,
		Initiator:      initiator,
		AmountCents:    amount,
		Currency:       strings.ToUpper(invoice.Currency),
		Active:         true,
		SaveCard:       saveCard,
		sealedPhone:    sealedPhone,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if card != nil {
		charge.CardID = card.ID
	}

	err = s.store.CreateCardCharge(ctx, charge)
	if errors.Is(err, storage.ErrDuplicate) {
		return nil, apperr.ErrCardPaymentPending
	}
	if err != nil {
		return nil, err
	}
	return charge, nil
}

func (s *Service) runCardCharge(ctx context.Context, charge *CardCharge, card *Card,
	invoice *Invoice, email string, req CardPaymentReq) (*cardpay.Result, error) {

	description := s.chargeDescription(ctx, invoice)

	if card == nil {
		return s.cards.Charge(ctx, cardpay.ChargeRequest{
			RequestID:   charge.ID,
			InvoiceID:   invoice.ID,
			AccountID:   invoice.OrganizationID,
			Description: description,
			AmountCents: charge.AmountCents,
			Currency:    charge.Currency,
			Cryptogram:  req.Cryptogram,
			CardHolder:  req.CardHolder,
			IPAddress:   req.IPAddress,
			Payer:       cardpay.Payer{Phone: req.Phone, Email: email},
			SaveCard:    req.SaveCard,
		})
	}

	token, phone, err := s.cardToken(card)
	if err != nil {
		return nil, err
	}
	if req.Phone != "" {
		phone = req.Phone
	}

	return s.cards.ChargeToken(ctx, cardpay.TokenRequest{
		RequestID:   charge.ID,
		InvoiceID:   invoice.ID,
		AccountID:   invoice.OrganizationID,
		Description: description,
		AmountCents: charge.AmountCents,
		Currency:    charge.Currency,
		Token:       token,
		IPAddress:   req.IPAddress,
		Payer:       cardpay.Payer{Phone: phone, Email: email},
		ByCustomer:  charge.Initiator == ByCustomer,
	})
}

func (s *Service) applyCardTransaction(ctx context.Context, charge *CardCharge,
	transaction *cardpay.Transaction) error {

	now := nowUTC()
	reason := cardReviewReason(charge, transaction)

	err := s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		TransactionID: transaction.ID,
		Status:        transaction.Status,
		ReasonCode:    transaction.ReasonCode,
		Reason:        transaction.Reason,
		Message:       transaction.CardHolderMessage,
		Active:        charge.Active && reason == "" && !transaction.Status.Final(),
		NeedsReview:   reason != "",
		ReviewReason:  reason,
		Now:           now,
	})
	if errors.Is(err, storage.ErrDuplicate) {
		return fmt.Errorf("billing: transaction %d already belongs to another payment", transaction.ID)
	}
	if err != nil {
		return err
	}

	if reason != "" {
		slog.Error("card payment needs a human, nothing is credited",
			"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
			"transaction_id", transaction.ID, "status", transaction.Status, "reason", reason)
		return nil
	}
	return s.creditCardTransaction(ctx, charge, transaction)
}

func (s *Service) creditCardTransaction(ctx context.Context, charge *CardCharge,
	transaction *cardpay.Transaction) error {

	now := nowUTC()
	if !transaction.Status.Paid() {
		return nil
	}

	if charge.SaveCard && transaction.Card.Token != "" {
		phone, err := s.vault.Open(charge.sealedPhone)
		if err != nil {
			return err
		}
		if _, err := s.saveCard(ctx, charge.OrganizationID, transaction, phone); err != nil {
			slog.Error("payment went through but the card was not saved",
				"charge_id", charge.ID, "organization_id", charge.OrganizationID, "error", err)
		}
	}
	if charge.CardID != "" {
		if err := s.store.TouchCard(ctx, charge.CardID, now); err != nil {
			return err
		}
	}
	if charge.InvoiceID == "" || charge.AppliedCents >= charge.AmountCents {
		return nil
	}

	if err := s.ApplyPayment(ctx, PaymentEvent{
		Provider:          charge.Provider,
		ProviderPaymentID: strconv.FormatInt(transaction.ID, 10),
		InvoiceID:         charge.InvoiceID,
		AmountCents:       charge.AmountCents,
		Currency:          charge.Currency,
	}); err != nil {
		if !errors.Is(err, ErrPaymentOnAnotherInvoice) {
			return err
		}
		slog.Error("the provider reports a card payment we already know under another invoice, "+
			"nothing was credited: sort it out by hand",
			"charge_id", charge.ID, "invoice_id", charge.InvoiceID, "error", err)
		return s.store.MarkCardChargeForReview(ctx, charge.ID,
			"this payment is already known under another invoice", now)
	}

	slog.Info("card payment credited", "charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"transaction_id", transaction.ID, "amount_cents", charge.AmountCents)
	return s.store.SetCardChargeApplied(ctx, charge.ID, charge.AmountCents)
}

func cardReviewReason(charge *CardCharge, transaction *cardpay.Transaction) string {
	switch {
	case !transaction.Status.Known():
		return fmt.Sprintf("unknown transaction status %q", transaction.Status)
	case transaction.Status == cardpay.StatusAuthorized && charge.Purpose == PurposePayment:
		return "the terminal works in two stages: the money is on hold and was never taken"
	case charge.InvoiceID != "" && transaction.InvoiceID != "" &&
		transaction.InvoiceID != charge.InvoiceID:
		return fmt.Sprintf("provider says invoice %s, we asked for %s",
			transaction.InvoiceID, charge.InvoiceID)
	case transaction.AccountID != "" && transaction.AccountID != charge.OrganizationID:
		return fmt.Sprintf("provider says account %s, we asked for %s",
			transaction.AccountID, charge.OrganizationID)
	case transaction.Currency != "" && !strings.EqualFold(transaction.Currency, charge.Currency):
		return fmt.Sprintf("paid in %s instead of %s", transaction.Currency, charge.Currency)
	}

	if transaction.Status.Paid() || transaction.Status == cardpay.StatusAuthorized {
		cents, err := centsOf(transaction.Amount)
		if err != nil {
			return err.Error()
		}
		if cents != charge.AmountCents {
			return fmt.Sprintf("provider says %d cents, we asked for %d", cents, charge.AmountCents)
		}
	}
	return ""
}

func (s *Service) noCardChargeUnderReview(ctx context.Context, invoiceID string) error {
	charge, err := s.store.CardChargeUnderReview(ctx, invoiceID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	slog.Warn("a new card payment was asked for while an earlier one waits for a human",
		"invoice_id", invoiceID, "charge_id", charge.ID, "reason", charge.ReviewReason)
	return apperr.ErrPaymentUnderReview
}

func (s *Service) reload(ctx context.Context, charge *CardCharge) (*CardCharge, *cardpay.Challenge, error) {
	fresh, err := s.store.CardChargeByID(ctx, charge.ID)
	if err != nil {
		return nil, nil, err
	}
	return fresh, nil, nil
}

func (s *Service) CardChargeFor(ctx context.Context, orgID, invoiceID string) (*CardCharge, error) {
	invoice, err := s.invoiceOf(ctx, orgID, invoiceID)
	if err != nil {
		return nil, err
	}

	charge, err := s.store.LatestCardCharge(ctx, invoice.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return charge, nil
}

func (s *Service) Complete3DS(ctx context.Context, chargeID, md, paRes string) (*CardCharge, error) {
	if err := s.requireCards(); err != nil {
		return nil, err
	}

	charge, err := s.store.CardChargeByID(ctx, chargeID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	transactionID, err := strconv.ParseInt(strings.TrimSpace(md), 10, 64)
	if err != nil || transactionID != charge.TransactionID {
		return nil, apperr.ErrThreeDSInvalid
	}
	if charge.Status != cardpay.StatusAwaitingAuthentication {
		return charge, nil
	}
	if strings.TrimSpace(paRes) == "" {
		return nil, apperr.ErrThreeDSInvalid
	}

	result, err := s.cards.Complete3DS(ctx, cardpay.Confirm3DSRequest{
		RequestID:     charge.ID + "-3ds",
		TransactionID: transactionID,
		PaRes:         paRes,
	})
	if err != nil {
		slog.Warn("could not finish 3-d secure, the payment stays open and the poller will settle it",
			"charge_id", charge.ID, "transaction_id", transactionID, "error", err)
		return nil, cardProviderError(err)
	}
	if result.Pending() {
		return nil, apperr.ErrThreeDSInvalid
	}

	if charge.Purpose == PurposeVerify {
		phone, err := s.vault.Open(charge.sealedPhone)
		if err != nil {
			return nil, err
		}
		if err := s.finishVerify(ctx, charge, result.Transaction, phone, activity.Actor{}); err != nil {
			return nil, err
		}
		return s.store.CardChargeByID(ctx, charge.ID)
	}

	if err := s.applyCardTransaction(ctx, charge, result.Transaction); err != nil {
		return nil, err
	}
	if result.Transaction.Status == cardpay.StatusDeclined {
		return nil, declined(result.Transaction)
	}
	return s.store.CardChargeByID(ctx, charge.ID)
}

const (
	CheckAccepted     = 0
	CheckUnknownOrder = 10
	CheckWrongAccount = 11
	CheckWrongAmount  = 12
	CheckRefused      = 13
)

func (s *Service) HandleCardNotification(ctx context.Context, event, contentType string,
	body []byte, signatures []string) (int, error) {

	if err := s.requireCards(); err != nil {
		return CheckRefused, err
	}
	if err := s.cards.VerifySignature(body, signatures...); err != nil {
		if errors.Is(err, cardpay.ErrBadSignature) {
			return CheckRefused, apperr.ErrBadSignature
		}
		return CheckRefused, apperr.Invalid("callback cannot be verified: %s", err)
	}

	note, err := s.cards.ParseNotification(contentType, body)
	if err != nil {
		return CheckRefused, apperr.Invalid("callback body is not a notification: %s", err)
	}

	switch strings.ToLower(strings.TrimSpace(event)) {
	case "check":
		return s.checkNotification(ctx, note)
	case "pay":
		return CheckAccepted, s.payNotification(ctx, note)
	case "fail":
		return CheckAccepted, s.failNotification(ctx, note)
	case "refund":
		return CheckAccepted, s.refundNotification(ctx, note)
	default:
		return CheckRefused, apperr.Invalid("unknown notification %q", event)
	}
}

func (s *Service) checkNotification(ctx context.Context, note *cardpay.Notification) (int, error) {
	if note.InvoiceID == "" {
		slog.Warn("a card payment came without an invoice number, refusing it",
			"transaction_id", note.TransactionID)
		return CheckUnknownOrder, nil
	}

	invoice, err := s.store.GetInvoice(ctx, note.InvoiceID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return CheckUnknownOrder, nil
	}
	if err != nil {
		return CheckRefused, err
	}
	if note.AccountID != "" && note.AccountID != invoice.OrganizationID {
		return CheckWrongAccount, nil
	}
	if invoice.Status != InvoiceOpen {
		slog.Warn("a card payment came for an invoice that is not open, refusing it",
			"invoice_id", invoice.ID, "status", invoice.Status)
		return CheckRefused, nil
	}

	cents, err := centsOf(note.Amount)
	if err != nil {
		return CheckWrongAmount, nil
	}

	expected := invoice.AmountCents
	if charge, err := s.store.ActiveCardCharge(ctx, invoice.ID); err == nil {
		expected = charge.AmountCents
	} else if !errors.Is(err, storage.ErrNotFound) {
		return CheckRefused, err
	}
	if cents != expected {
		slog.Warn("a card payment came for the wrong amount, refusing it",
			"invoice_id", invoice.ID, "asked_cents", expected, "came_cents", cents)
		return CheckWrongAmount, nil
	}
	return CheckAccepted, nil
}

func (s *Service) payNotification(ctx context.Context, note *cardpay.Notification) error {
	charge, err := s.cardChargeBehind(ctx, note)
	if err != nil {
		return err
	}

	status := note.Status
	if status == "" {
		status = cardpay.StatusCompleted
	}
	return s.applyCardTransaction(ctx, charge, transactionOf(note, status))
}

func (s *Service) failNotification(ctx context.Context, note *cardpay.Notification) error {
	charge, err := s.store.CardChargeByTransaction(ctx, ProviderCloudPayments, note.TransactionID)
	if errors.Is(err, storage.ErrNotFound) {
		slog.Warn("a failed card payment we never started",
			"transaction_id", note.TransactionID, "invoice_id", note.InvoiceID)
		return nil
	}
	if err != nil {
		return err
	}

	slog.Info("card payment failed", "charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"transaction_id", note.TransactionID, "reason_code", note.ReasonCode, "reason", note.Reason)
	return s.applyCardTransaction(ctx, charge, transactionOf(note, cardpay.StatusDeclined))
}

func (s *Service) refundNotification(ctx context.Context, note *cardpay.Notification) error {
	charge, err := s.store.CardChargeByTransaction(ctx, ProviderCloudPayments, note.Subject())
	if errors.Is(err, storage.ErrNotFound) {
		slog.Error("money was refunded for a card payment we do not know",
			"transaction_id", note.Subject(), "invoice_id", note.InvoiceID)
		return nil
	}
	if err != nil {
		return err
	}

	if charge.AppliedCents > 0 {
		cents, err := centsOf(note.Amount)
		if err != nil {
			slog.Error("a refund arrived with an amount we cannot read, nothing was subtracted",
				"charge_id", charge.ID, "amount", note.Amount, "error", err)
		} else {
			if cents > charge.AppliedCents {
				cents = charge.AppliedCents
			}
			refundID := "refund-" + strconv.FormatInt(note.TransactionID, 10)
			if err := s.recordRefund(ctx, ProviderCloudPayments, refundID, charge.InvoiceID,
				charge.OrganizationID, charge.Currency, cents); err != nil {
				return err
			}
		}
	}

	slog.Error("card payment was refunded, the subscription is still on: decide by hand",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"organization_id", charge.OrganizationID, "credited_cents", charge.AppliedCents)

	return s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		Status:       charge.Status,
		Active:       false,
		NeedsReview:  true,
		ReviewReason: "the money was refunded after the invoice had been paid",
		Now:          nowUTC(),
	})
}

func (s *Service) cardChargeBehind(ctx context.Context, note *cardpay.Notification) (*CardCharge, error) {
	charge, err := s.store.CardChargeByTransaction(ctx, ProviderCloudPayments, note.TransactionID)
	if err == nil {
		return charge, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	if note.InvoiceID == "" {
		return nil, fmt.Errorf("billing: card transaction %d belongs to no invoice", note.TransactionID)
	}
	invoice, err := s.store.GetInvoice(ctx, note.InvoiceID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return nil, fmt.Errorf("billing: card transaction %d names invoice %s that does not exist",
			note.TransactionID, note.InvoiceID)
	}
	if err != nil {
		return nil, err
	}

	cents, err := centsOf(note.Amount)
	if err != nil {
		return nil, fmt.Errorf("billing: card transaction %d: %w", note.TransactionID, err)
	}

	now := nowUTC()
	adopted := &CardCharge{
		ID:             storage.NewID(),
		OrganizationID: invoice.OrganizationID,
		InvoiceID:      invoice.ID,
		Provider:       ProviderCloudPayments,
		TransactionID:  note.TransactionID,
		Status:         note.Status,
		Purpose:        PurposePayment,
		Initiator:      ByCustomer,
		AmountCents:    cents,
		Currency:       note.Currency,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err = s.store.CreateCardCharge(ctx, adopted)
	if errors.Is(err, storage.ErrDuplicate) {
		return s.store.CardChargeByTransaction(ctx, ProviderCloudPayments, note.TransactionID)
	}
	if err != nil {
		return nil, err
	}

	slog.Warn("card payment was missing in our database, restored from the notification",
		"invoice_id", invoice.ID, "transaction_id", note.TransactionID)
	return adopted, nil
}

func transactionOf(note *cardpay.Notification, status cardpay.Status) *cardpay.Transaction {
	return &cardpay.Transaction{
		ID:                note.TransactionID,
		InvoiceID:         note.InvoiceID,
		AccountID:         note.AccountID,
		Status:            status,
		Amount:            note.Amount,
		Currency:          note.Currency,
		ReasonCode:        note.ReasonCode,
		Reason:            note.Reason,
		CardHolderMessage: note.CardHolderMessage,
		TestMode:          note.TestMode,
		Card:              note.Card,
	}
}

func (s *Service) RunCardCharges(ctx context.Context, interval time.Duration) {
	if !s.CardsEnabled() {
		return
	}
	if interval <= 0 {
		interval = time.Minute
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	slog.Info("card payment poller started", "interval", interval)

	for {
		if err := s.PollCardCharges(ctx); err != nil && ctx.Err() == nil {
			slog.Error("card payment poll failed", "error", err)
		}

		select {
		case <-ctx.Done():
			slog.Info("card payment poller stopped")
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) PollCardCharges(ctx context.Context) error {
	if !s.CardsEnabled() {
		return nil
	}

	now := nowUTC()

	stale, err := s.store.ExpireStaleCardCharges(ctx, now.Add(-cardChargeMaxAge), now)
	if err != nil {
		return err
	}
	for i := range stale {
		slog.Warn("card payment is too old to wait for, it is closed",
			"charge_id", stale[i].ID, "invoice_id", stale[i].InvoiceID,
			"transaction_id", stale[i].TransactionID)
	}

	var failures []error
	if err := s.settleReviewedCardCharges(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := s.resolveLostCardCharges(ctx, now); err != nil {
		failures = append(failures, err)
	}

	charges, err := s.store.ListPollableCardCharges(ctx, now.Add(-cardChargeMaxAge), cardChargeBatch)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}

	for i := range charges {
		if err := s.refreshCardCharge(ctx, &charges[i]); err != nil {
			failures = append(failures, fmt.Errorf("card charge %s: %w", charges[i].ID, err))
			if err := s.store.TouchCardCharge(ctx, charges[i].ID, nowUTC()); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func (s *Service) settleReviewedCardCharges(ctx context.Context) error {
	charges, err := s.store.ListReviewedCardCharges(ctx, cardChargeBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range charges {
		if err := s.settleReviewedCard(ctx, &charges[i]); err != nil {
			failures = append(failures, fmt.Errorf("card charge %s: %w", charges[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) settleReviewedCard(ctx context.Context, charge *CardCharge) error {
	if charge.TransactionID <= 0 {
		slog.Warn("an operator approved a card attempt that never reached the provider, nothing to credit",
			"charge_id", charge.ID, "invoice_id", charge.InvoiceID, "was", charge.ReviewReason)
		return s.store.ClearCardChargeReview(ctx, charge.ID, nowUTC())
	}

	transaction, err := s.cards.Transaction(ctx, charge.TransactionID)
	if err != nil {
		return err
	}

	slog.Warn("an operator approved this card payment by hand, crediting it now",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"transaction_id", charge.TransactionID, "was", charge.ReviewReason)

	if err := s.creditCardTransaction(ctx, charge, transaction); err != nil {
		return err
	}
	return s.store.ClearCardChargeReview(ctx, charge.ID, nowUTC())
}

func (s *Service) resolveLostCardCharges(ctx context.Context, now time.Time) error {
	charges, err := s.store.ListUnresolvedCardCharges(ctx, now.Add(-cardResolveAfter), cardChargeBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range charges {
		if err := s.resolveCardCharge(ctx, &charges[i]); err != nil {
			failures = append(failures, fmt.Errorf("card charge %s: %w", charges[i].ID, err))
			if err := s.store.TouchCardCharge(ctx, charges[i].ID, nowUTC()); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func (s *Service) resolveCardCharge(ctx context.Context, charge *CardCharge) error {
	transaction, err := s.cards.FindByInvoice(ctx, charge.InvoiceID)
	if errors.Is(err, cardpay.ErrNotFound) {
		slog.Warn("the provider knows no transaction for this invoice, the attempt never went through",
			"charge_id", charge.ID, "invoice_id", charge.InvoiceID)
		return s.closeLostCardCharge(ctx, charge)
	}
	if err != nil {
		return err
	}

	owner, err := s.store.CardChargeByTransaction(ctx, ProviderCloudPayments, transaction.ID)
	if err == nil && owner.ID != charge.ID {
		slog.Warn("the transaction found for this invoice belongs to another attempt",
			"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
			"transaction_id", transaction.ID, "owner_charge_id", owner.ID)
		return s.closeLostCardCharge(ctx, charge)
	}
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}

	slog.Warn("recovered a card payment whose answer was lost",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"transaction_id", transaction.ID, "status", transaction.Status)
	return s.applyCardTransaction(ctx, charge, transaction)
}

func (s *Service) closeLostCardCharge(ctx context.Context, charge *CardCharge) error {
	return s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		Status: cardpay.StatusCancelled,
		Active: false,
		Now:    nowUTC(),
	})
}

func (s *Service) refreshCardCharge(ctx context.Context, charge *CardCharge) error {
	transaction, err := s.cards.Transaction(ctx, charge.TransactionID)
	if errors.Is(err, cardpay.ErrNotFound) {
		return s.abandonCardCharge(ctx, charge, "the provider does not know this transaction any more")
	}
	if err != nil {
		if charge.CreatedAt.Before(nowUTC().Add(-cardChargeMaxAge)) {
			return s.abandonCardCharge(ctx, charge, "the provider has not answered about it for too long")
		}
		return err
	}

	if charge.Purpose == PurposeVerify {
		if transaction.Status == cardpay.StatusAwaitingAuthentication {
			return s.store.TouchCardCharge(ctx, charge.ID, nowUTC())
		}
		phone, err := s.vault.Open(charge.sealedPhone)
		if err != nil {
			return err
		}
		return s.finishVerify(ctx, charge, transaction, phone, activity.Actor{})
	}
	return s.applyCardTransaction(ctx, charge, transaction)
}

func (s *Service) abandonCardCharge(ctx context.Context, charge *CardCharge, why string) error {
	slog.Error("card payment is closed without an answer from the provider",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID,
		"transaction_id", charge.TransactionID, "reason", why)

	return s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		Status: cardpay.StatusCancelled,
		Active: false,
		Now:    nowUTC(),
	})
}

func (s *Service) chargeAutoRenewals(ctx context.Context) error {
	if !s.CardsEnabled() {
		return nil
	}

	invoices, err := s.store.ListOpenInvoices(ctx, repairBatch)
	if err != nil {
		return err
	}

	var failures []error
	for i := range invoices {
		if err := s.autoRenew(ctx, &invoices[i]); err != nil {
			failures = append(failures, fmt.Errorf("invoice %s: %w", invoices[i].ID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Service) autoRenew(ctx context.Context, invoice *Invoice) error {
	now := nowUTC()
	if now.Before(invoice.PeriodStart.Add(-autoChargeLead)) {
		return nil
	}
	if !cardpay.SupportedCurrency(invoice.Currency) {
		return nil
	}

	sub, err := s.store.GetSubscriptionByID(ctx, invoice.SubscriptionID)
	if err != nil {
		return err
	}
	if !sub.AutoRenew {
		return nil
	}
	if sub.PaymentMethod != MethodCard {
		slog.Warn("automatic renewal is on but the subscription is set to another payment method",
			"organization_id", invoice.OrganizationID, "invoice_id", invoice.ID,
			"payment_method", sub.PaymentMethod)
		return nil
	}
	switch {
	case sub.CancelAtPeriodEnd:
		return nil
	case !sub.Status.Live():
		return nil
	case !invoice.PeriodStart.Equal(sub.CurrentPeriodEnd):
		return nil
	}

	attempts, last, err := s.store.AutoChargeAttempts(ctx, invoice.ID)
	if err != nil {
		return err
	}
	if attempts >= autoChargeTries {
		return nil
	}
	if attempts > 0 && now.Before(last.Add(autoChargeBackoff[attempts-1])) {
		return nil
	}
	if err := s.noCardChargeUnderReview(ctx, invoice.ID); err != nil {
		return nil
	}

	card, err := s.defaultCard(ctx, invoice.OrganizationID)
	if errors.Is(err, storage.ErrNotFound) {
		slog.Warn("automatic renewal is on but there is no card to charge",
			"organization_id", invoice.OrganizationID, "invoice_id", invoice.ID)
		return nil
	}
	if err != nil {
		return err
	}
	if card.Expired(now) {
		slog.Warn("the saved card has expired, automatic renewal cannot go through",
			"organization_id", invoice.OrganizationID, "card_id", card.ID)
		return nil
	}

	remainder, err := s.store.PaidTotal(ctx, invoice.ID)
	if err != nil {
		return err
	}
	remainder = invoice.AmountCents - remainder
	if remainder <= 0 {
		return s.settle(ctx, invoice.ID)
	}

	charge, err := s.openCardCharge(ctx, invoice, card, remainder, ByMerchant, false, "")
	if errors.Is(err, apperr.ErrCardPaymentPending) {
		return nil
	}
	if err != nil {
		return err
	}

	slog.Info("charging the saved card for a renewal", "organization_id", invoice.OrganizationID,
		"invoice_id", invoice.ID, "card_id", card.ID, "amount_cents", remainder, "attempt", attempts+1)

	result, err := s.runCardCharge(ctx, charge, card, invoice, "", CardPaymentReq{})
	if err != nil {
		return s.failCharge(ctx, charge, err)
	}
	if result.Pending() {
		slog.Error("the bank asked for 3-d secure on an automatic charge, it cannot be answered",
			"charge_id", charge.ID, "invoice_id", invoice.ID)
		return s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
			TransactionID: result.Challenge.TransactionID,
			Status:        cardpay.StatusAwaitingAuthentication,
			Active:        false,
			NeedsReview:   true,
			ReviewReason:  "the bank asked for 3-d secure on a charge nobody is watching",
			Now:           nowUTC(),
		})
	}

	if err := s.applyCardTransaction(ctx, charge, result.Transaction); err != nil {
		return err
	}
	if result.Transaction.Status == cardpay.StatusDeclined {
		slog.Warn("automatic renewal was declined", "organization_id", invoice.OrganizationID,
			"invoice_id", invoice.ID, "reason_code", result.Transaction.ReasonCode,
			"attempt", attempts+1, "attempts_left", autoChargeTries-attempts-1)
	}
	return nil
}
