package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

func (s *Service) CardsEnabled() bool { return s.cards != nil && s.vault != nil }

func (s *Service) requireCards() error {
	if !s.CardsEnabled() {
		return apperr.ErrCardUnavailable
	}
	return nil
}

func (s *Service) Cards(ctx context.Context, orgID string) ([]Card, error) {
	cards, err := s.store.ListCards(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if len(cards) == 0 {
		return cards, nil
	}

	for i := range cards {
		if cards[i].Default {
			return cards, nil
		}
	}

	slog.Warn("organization has cards but none of them is the default one, promoting the newest",
		"organization_id", orgID)
	if err := s.store.MakeCardDefault(ctx, orgID, cards[0].ID, nowUTC()); err != nil {
		return nil, err
	}
	cards[0].Default = true
	return cards, nil
}

func (s *Service) defaultCard(ctx context.Context, orgID string) (*Card, error) {
	card, err := s.store.DefaultCard(ctx, orgID)
	if err == nil {
		return card, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	cards, err := s.Cards(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if len(cards) == 0 {
		return nil, storage.ErrNotFound
	}
	return &cards[0], nil
}

type AttachCardReq struct {
	Cryptogram string
	CardHolder string
	Phone      string
	IPAddress  string
	Currency   string
}

func (s *Service) AttachCard(ctx context.Context, orgID string, actor activity.Actor,
	req AttachCardReq) (*CardCharge, *cardpay.Challenge, error) {

	if err := s.requireCards(); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(req.Cryptogram) == "" {
		return nil, nil, apperr.Invalid("cryptogram is required: build it with checkout.js")
	}

	currency, err := s.cardCurrency(ctx, orgID, req.Currency)
	if err != nil {
		return nil, nil, err
	}

	sealedPhone, err := s.vault.Seal(strings.TrimSpace(req.Phone))
	if err != nil {
		return nil, nil, err
	}

	now := nowUTC()
	charge := &CardCharge{
		ID:             storage.NewID(),
		OrganizationID: orgID,
		Provider:       ProviderCloudPayments,
		Purpose:        PurposeVerify,
		Initiator:      ByCustomer,
		AmountCents:    s.cfg.CardVerifyCents,
		Currency:       currency,
		SaveCard:       true,
		sealedPhone:    sealedPhone,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.CreateCardCharge(ctx, charge); err != nil {
		return nil, nil, err
	}

	result, err := s.cards.Charge(ctx, cardpay.ChargeRequest{
		RequestID:   charge.ID,
		AccountID:   orgID,
		Description: "Card check",
		AmountCents: charge.AmountCents,
		Currency:    charge.Currency,
		Cryptogram:  req.Cryptogram,
		CardHolder:  req.CardHolder,
		IPAddress:   req.IPAddress,
		Payer:       cardpay.Payer{Phone: req.Phone},
		SaveCard:    true,
		Hold:        true,
	})
	if err != nil {
		return nil, nil, s.failCharge(ctx, charge, err)
	}

	if result.Pending() {
		if err := s.holdChallenge(ctx, charge, result.Challenge); err != nil {
			return nil, nil, err
		}
		return charge, result.Challenge, nil
	}

	if err := s.finishVerify(ctx, charge, result.Transaction, req.Phone, actor); err != nil {
		return nil, nil, err
	}
	return charge, nil, nil
}

func (s *Service) finishVerify(ctx context.Context, charge *CardCharge,
	transaction *cardpay.Transaction, phone string, actor activity.Actor) error {

	reason := cardReviewReason(charge, transaction)

	if transaction.Status == cardpay.StatusDeclined || reason != "" {
		if err := s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
			TransactionID: transaction.ID,
			Status:        transaction.Status,
			ReasonCode:    transaction.ReasonCode,
			Reason:        transaction.Reason,
			Message:       transaction.CardHolderMessage,
			Active:        false,
			NeedsReview:   reason != "",
			ReviewReason:  reason,
			Now:           nowUTC(),
		}); err != nil {
			return err
		}
		if transaction.Status == cardpay.StatusDeclined {
			return declined(transaction)
		}
		slog.Error("card check needs a human", "charge_id", charge.ID,
			"organization_id", charge.OrganizationID, "reason", reason)
		return apperr.Invalid("card check did not go through, try another card")
	}

	if transaction.Card.Token == "" {
		slog.Error("card check succeeded but the provider returned no token: "+
			"turn on card token saving in the CloudPayments dashboard",
			"charge_id", charge.ID, "transaction_id", transaction.ID)
		s.releaseHold(ctx, charge, transaction)
		return apperr.ErrCardTokenMissing
	}

	card, err := s.saveCard(ctx, charge.OrganizationID, transaction, phone)
	if err != nil {
		s.releaseHold(ctx, charge, transaction)
		return err
	}
	if err := s.releaseHold(ctx, charge, transaction); err != nil {
		return err
	}

	s.record(ctx, charge.OrganizationID, actor, activity.ActionBillingCardAdded,
		activity.TypeCreate, card.Mask)
	slog.Info("card attached", "organization_id", charge.OrganizationID,
		"card_id", card.ID, "mask", card.Mask)
	return nil
}

func (s *Service) releaseHold(ctx context.Context, charge *CardCharge,
	transaction *cardpay.Transaction) error {

	update := CardChargeUpdate{
		TransactionID: transaction.ID,
		Status:        cardpay.StatusCancelled,
		Message:       transaction.CardHolderMessage,
		Active:        false,
		Now:           nowUTC(),
	}

	if err := s.cards.Void(ctx, charge.ID+"-void", transaction.ID); err != nil {
		slog.Error("the hold taken to check a card was not released, release it in the dashboard",
			"charge_id", charge.ID, "transaction_id", transaction.ID,
			"amount_cents", charge.AmountCents, "error", err)

		update.Status = cardpay.StatusAuthorized
		update.NeedsReview = true
		update.ReviewReason = "the hold taken to check the card was not released"
	}

	return s.store.SaveCardChargeUpdate(ctx, charge.ID, update)
}

func (s *Service) saveCard(ctx context.Context, orgID string,
	transaction *cardpay.Transaction, phone string) (*Card, error) {

	sealedToken, err := s.vault.Seal(transaction.Card.Token)
	if err != nil {
		return nil, err
	}
	sealedPhone, err := s.vault.Seal(strings.TrimSpace(phone))
	if err != nil {
		return nil, err
	}

	now := nowUTC()
	card := &Card{
		ID:             storage.NewID(),
		OrganizationID: orgID,
		Provider:       ProviderCloudPayments,
		Mask:           transaction.Card.Mask,
		Type:           transaction.Card.Type,
		ExpMonth:       transaction.Card.ExpMonth,
		ExpYear:        transaction.Card.ExpYear,
		sealedToken:    sealedToken,
		sealedPhone:    sealedPhone,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	hash := secret.Hash(transaction.Card.Token)
	err = s.store.CreateCard(ctx, card, hash)
	if errors.Is(err, storage.ErrDuplicate) {
		card, err = s.store.ReplaceCardSecrets(ctx, orgID, ProviderCloudPayments, hash, card, now)
	}
	if err != nil {
		return nil, err
	}

	if _, err := s.store.DefaultCard(ctx, orgID); errors.Is(err, storage.ErrNotFound) {
		if err := s.store.MakeCardDefault(ctx, orgID, card.ID, now); err != nil {
			return nil, err
		}
		card.Default = true
	} else if err != nil {
		return nil, err
	}
	return card, nil
}

func (s *Service) RemoveCard(ctx context.Context, orgID string, actor activity.Actor, cardID string) error {
	card, err := s.store.CardByID(ctx, orgID, cardID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return apperr.ErrNotFound
	}
	if err != nil {
		return err
	}

	if err := s.store.DeleteCard(ctx, orgID, cardID); errors.Is(err, storage.ErrNotFound) {
		return apperr.ErrNotFound
	} else if err != nil {
		return err
	}

	now := nowUTC()

	left, err := s.store.ListCards(ctx, orgID)
	if err != nil {
		return err
	}
	switch {
	case len(left) == 0:
		if _, err := s.store.SetAutoRenew(ctx, orgID, false, now); err != nil &&
			!errors.Is(err, storage.ErrNotFound) {
			return err
		}
		slog.Info("the last card was removed, automatic renewal is off",
			"organization_id", orgID)
	case card.Default:
		if err := s.store.MakeCardDefault(ctx, orgID, left[0].ID, now); err != nil {
			return err
		}
	}

	s.record(ctx, orgID, actor, activity.ActionBillingCardRemoved, activity.TypeDelete, card.Mask)
	slog.Info("card removed", "organization_id", orgID, "card_id", cardID)
	return nil
}

func (s *Service) MakeCardDefault(ctx context.Context, orgID string,
	actor activity.Actor, cardID string) (*Card, error) {

	card, err := s.store.CardByID(ctx, orgID, cardID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidID) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	if err := s.store.MakeCardDefault(ctx, orgID, cardID, nowUTC()); err != nil {
		return nil, err
	}
	card.Default = true

	s.record(ctx, orgID, actor, activity.ActionBillingCardDefault, activity.TypeUpdate, card.Mask)
	return card, nil
}

func (s *Service) SetAutoRenew(ctx context.Context, orgID string,
	actor activity.Actor, enabled bool) (*Subscription, error) {

	if enabled {
		if err := s.requireCards(); err != nil {
			return nil, err
		}
		if _, err := s.defaultCard(ctx, orgID); errors.Is(err, storage.ErrNotFound) {
			return nil, apperr.ErrAutoRenewNeedsCard
		} else if err != nil {
			return nil, err
		}
	}

	sub, err := s.store.SetAutoRenew(ctx, orgID, enabled, nowUTC())
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.Invalid("there is no subscription to renew, choose a plan first")
	}
	if err != nil {
		return nil, err
	}

	s.record(ctx, orgID, actor, activity.ActionBillingAutoRenew, activity.TypeUpdate,
		fmt.Sprintf("%t", enabled))
	slog.Info("automatic renewal changed", "organization_id", orgID, "enabled", enabled)
	return sub, nil
}

func (s *Service) cardCurrency(ctx context.Context, orgID, asked string) (string, error) {
	currency := strings.ToUpper(strings.TrimSpace(asked))
	if currency == "" {
		sub, err := s.store.GetSubscription(ctx, orgID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return "", err
		}
		if err == nil && sub.PlanID != "" {
			plan, err := s.store.Plan(ctx, sub.PlanID)
			if err == nil {
				currency = strings.ToUpper(strings.TrimSpace(plan.Currency))
			}
		}
	}
	if currency == "" {
		currency = s.cfg.CardCurrency
	}
	if !cardpay.SupportedCurrency(currency) {
		return "", apperr.Invalid("cards do not accept %s, only %s",
			currency, strings.Join(cardpay.SupportedCurrencies(), ", "))
	}
	return currency, nil
}

func (s *Service) cardToken(card *Card) (string, string, error) {
	token, err := s.vault.Open(card.sealedToken)
	if err != nil {
		return "", "", fmt.Errorf("billing: card %s: %w", card.ID, err)
	}
	if token == "" {
		return "", "", fmt.Errorf("billing: card %s has no usable token", card.ID)
	}

	phone, err := s.vault.Open(card.sealedPhone)
	if err != nil {
		return "", "", fmt.Errorf("billing: card %s: %w", card.ID, err)
	}
	return token, phone, nil
}

func declined(transaction *cardpay.Transaction) error {
	return &apperr.PaymentDeclinedError{
		Message:    messageFor(transaction),
		ReasonCode: transaction.ReasonCode,
	}
}

func messageFor(transaction *cardpay.Transaction) string {
	if transaction.CardHolderMessage != "" {
		return transaction.CardHolderMessage
	}
	return "the bank refused the payment, use another card"
}

func (s *Service) failCharge(ctx context.Context, charge *CardCharge, cause error) error {
	if errors.Is(cause, cardpay.ErrUnavailable) {
		return s.holdCharge(ctx, charge, cause)
	}

	ctx, cancel := detach(ctx)
	defer cancel()

	if err := s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		Status: cardpay.StatusCancelled,
		Active: false,
		Now:    nowUTC(),
	}); err != nil {
		slog.Error("could not close a card payment that never started",
			"charge_id", charge.ID, "error", err)
	}
	return cardProviderError(cause)
}

func (s *Service) holdCharge(ctx context.Context, charge *CardCharge, cause error) error {
	slog.Error("cloudpayments did not answer, the fate of this charge is unknown",
		"charge_id", charge.ID, "invoice_id", charge.InvoiceID, "error", cause)

	if charge.InvoiceID != "" {
		return cardProviderError(cause)
	}

	ctx, cancel := detach(ctx)
	defer cancel()

	if err := s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		Status:       charge.Status,
		Active:       charge.Active,
		NeedsReview:  true,
		ReviewReason: "the provider did not answer, a hold may still be sitting on the card",
		Now:          nowUTC(),
	}); err != nil {
		slog.Error("could not mark an unanswered card check for review",
			"charge_id", charge.ID, "error", err)
	}
	return cardProviderError(cause)
}

func cardProviderError(err error) error {
	if errors.Is(err, cardpay.ErrRejected) {
		slog.Error("cloudpayments refused the request, check the public id, the api secret, "+
			"the amount and the currency", "error", err)
	}
	if errors.Is(err, cardpay.ErrUnavailable) || errors.Is(err, cardpay.ErrRejected) {
		return apperr.ErrPaymentProviderDown
	}
	return err
}

func (s *Service) holdChallenge(ctx context.Context, charge *CardCharge,
	challenge *cardpay.Challenge) error {

	if err := s.store.SaveCardChargeUpdate(ctx, charge.ID, CardChargeUpdate{
		TransactionID: challenge.TransactionID,
		Status:        cardpay.StatusAwaitingAuthentication,
		Active:        charge.InvoiceID != "",
		Now:           nowUTC(),
	}); err != nil {
		return err
	}
	charge.TransactionID = challenge.TransactionID
	charge.Status = cardpay.StatusAwaitingAuthentication
	return nil
}

func (s *Service) ThreeDSResponse(charge *CardCharge, challenge *cardpay.Challenge) ThreeDSResponse {
	return ThreeDSResponse{
		AcsURL:        challenge.AcsURL,
		PaReq:         challenge.PaReq,
		MD:            fmt.Sprintf("%d", challenge.TransactionID),
		TermURL:       s.cfg.ThreeDSURL + "/" + charge.ID,
		IFrameAllowed: challenge.IFrameAllowed,
	}
}

func (s *Service) CardsForReview(ctx context.Context, limit int) ([]CardCharge, error) {
	return s.store.ListCardChargesForReview(ctx, limit)
}
