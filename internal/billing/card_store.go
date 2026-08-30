package billing

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/cardpay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

type cardDoc struct {
	ID             bson.ObjectID `bson:"_id"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	Provider       string        `bson:"provider"`
	TokenHash      string        `bson:"token_hash"`
	TokenSealed    string        `bson:"token_sealed"`
	PhoneSealed    string        `bson:"phone_sealed,omitempty"`
	Mask           string        `bson:"mask"`
	Type           string        `bson:"type,omitempty"`
	ExpMonth       int           `bson:"exp_month,omitempty"`
	ExpYear        int           `bson:"exp_year,omitempty"`
	Default        bool          `bson:"default"`

	CreatedAt  time.Time  `bson:"created_at"`
	UpdatedAt  time.Time  `bson:"updated_at"`
	LastUsedAt *time.Time `bson:"last_used_at,omitempty"`
}

func (d cardDoc) toModel() *Card {
	card := &Card{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Provider:       d.Provider,
		Mask:           d.Mask,
		Type:           d.Type,
		ExpMonth:       d.ExpMonth,
		ExpYear:        d.ExpYear,
		Default:        d.Default,
		sealedToken:    d.TokenSealed,
		sealedPhone:    d.PhoneSealed,
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.UpdatedAt,
	}
	if d.LastUsedAt != nil {
		card.LastUsedAt = *d.LastUsedAt
	}
	return card
}

type cardChargeDoc struct {
	ID             bson.ObjectID  `bson:"_id"`
	OrganizationID bson.ObjectID  `bson:"organization_id"`
	InvoiceID      *bson.ObjectID `bson:"invoice_id,omitempty"`
	CardID         *bson.ObjectID `bson:"card_id,omitempty"`

	Provider      string `bson:"provider"`
	TransactionID int64  `bson:"transaction_id,omitempty"`
	Status        string `bson:"status"`
	Purpose       string `bson:"purpose"`
	Initiator     string `bson:"initiator"`

	AmountCents  int64  `bson:"amount_cents"`
	Currency     string `bson:"currency"`
	AppliedCents int64  `bson:"applied_cents"`

	ReasonCode int    `bson:"reason_code,omitempty"`
	Reason     string `bson:"reason,omitempty"`
	Message    string `bson:"message,omitempty"`

	Active       bool   `bson:"active"`
	NeedsReview  bool   `bson:"needs_review"`
	ReviewReason string `bson:"review_reason,omitempty"`
	SaveCard     bool   `bson:"save_card,omitempty"`
	PhoneSealed  string `bson:"phone_sealed,omitempty"`

	CreatedAt time.Time  `bson:"created_at"`
	UpdatedAt time.Time  `bson:"updated_at"`
	CheckedAt *time.Time `bson:"checked_at,omitempty"`
}

func (d cardChargeDoc) toModel() *CardCharge {
	charge := &CardCharge{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Provider:       d.Provider,
		TransactionID:  d.TransactionID,
		Status:         cardpay.Status(d.Status),
		Purpose:        CardPurpose(d.Purpose),
		Initiator:      CardInitiator(d.Initiator),
		AmountCents:    d.AmountCents,
		Currency:       d.Currency,
		AppliedCents:   d.AppliedCents,
		ReasonCode:     d.ReasonCode,
		Reason:         d.Reason,
		Message:        d.Message,
		Active:         d.Active,
		NeedsReview:    d.NeedsReview,
		ReviewReason:   d.ReviewReason,
		SaveCard:       d.SaveCard,
		sealedPhone:    d.PhoneSealed,
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.UpdatedAt,
	}
	if d.InvoiceID != nil {
		charge.InvoiceID = d.InvoiceID.Hex()
	}
	if d.CardID != nil {
		charge.CardID = d.CardID.Hex()
	}
	return charge
}

func (s *Store) ensureCardIndexes(ctx context.Context) error {
	if err := storage.EnsureIndexes(ctx, s.cards, "card", []mongo.IndexModel{
		{
			Keys: bson.D{
				{Key: "organization_id", Value: 1},
				{Key: "provider", Value: 1},
				{Key: "token_hash", Value: 1},
			},
			Options: options.Index().SetUnique(true).
				SetName("organization_id_1_provider_1_token_hash_1"),
		},
		{
			Keys: bson.D{{Key: "organization_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"default": true}).
				SetName("organization_id_1"),
		},
	}); err != nil {
		return err
	}

	return storage.EnsureIndexes(ctx, s.cardCharges, "card charge", []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "provider", Value: 1}, {Key: "transaction_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"transaction_id": bson.M{"$gt": int64(0)}}).
				SetName("provider_1_transaction_id_1"),
		},
		{
			Keys: bson.D{{Key: "invoice_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"active": true, "invoice_id": bson.M{"$exists": true}}).
				SetName("invoice_id_1"),
		},
	})
}

func (s *Store) CreateCard(ctx context.Context, card *Card, tokenHash string) error {
	id, err := storage.ObjectID(card.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(card.OrganizationID)
	if err != nil {
		return err
	}

	doc := cardDoc{
		ID:             id,
		OrganizationID: orgID,
		Provider:       card.Provider,
		TokenHash:      tokenHash,
		TokenSealed:    card.sealedToken,
		PhoneSealed:    card.sealedPhone,
		Mask:           card.Mask,
		Type:           card.Type,
		ExpMonth:       card.ExpMonth,
		ExpYear:        card.ExpYear,
		Default:        card.Default,
		CreatedAt:      card.CreatedAt,
		UpdatedAt:      card.UpdatedAt,
	}

	if _, err := s.cards.InsertOne(ctx, doc); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("billing: create card: %w", err)
	}
	return nil
}

func (s *Store) ReplaceCardSecrets(ctx context.Context, orgID, provider, tokenHash string,
	card *Card, now time.Time) (*Card, error) {

	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	var d cardDoc
	err = s.cards.FindOneAndUpdate(ctx,
		bson.M{"organization_id": parsed, "provider": provider, "token_hash": tokenHash},
		bson.M{"$set": replacementOf(card, now)},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "replace card secrets")
	}
	return d.toModel(), nil
}

func replacementOf(card *Card, now time.Time) bson.M {
	set := bson.M{
		"token_sealed": card.sealedToken,
		"mask":         card.Mask,
		"type":         card.Type,
		"exp_month":    card.ExpMonth,
		"exp_year":     card.ExpYear,
		"updated_at":   now,
	}
	if card.sealedPhone != "" {
		set["phone_sealed"] = card.sealedPhone
	}
	return set
}

func (s *Store) ListCards(ctx context.Context, orgID string) ([]Card, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.cards.Find(ctx,
		bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("billing: list cards: %w", err)
	}

	var docs []cardDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode cards: %w", err)
	}

	cards := make([]Card, 0, len(docs))
	for _, d := range docs {
		cards = append(cards, *d.toModel())
	}
	return cards, nil
}

func (s *Store) CardByID(ctx context.Context, orgID, id string) (*Card, error) {
	parsedOrg, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d cardDoc
	if err := s.cards.FindOne(ctx, bson.M{"_id": parsed, "organization_id": parsedOrg}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get card")
	}
	return d.toModel(), nil
}

func (s *Store) DefaultCard(ctx context.Context, orgID string) (*Card, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	var d cardDoc
	err = s.cards.FindOne(ctx, bson.M{"organization_id": parsed, "default": true}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "default card")
	}
	return d.toModel(), nil
}

func (s *Store) MakeCardDefault(ctx context.Context, orgID, cardID string, now time.Time) error {
	parsedOrg, err := storage.ObjectID(orgID)
	if err != nil {
		return err
	}
	parsed, err := storage.ObjectID(cardID)
	if err != nil {
		return err
	}

	if _, err := s.cards.UpdateMany(ctx,
		bson.M{"organization_id": parsedOrg, "default": true, "_id": bson.M{"$ne": parsed}},
		bson.M{"$set": bson.M{"default": false, "updated_at": now}}); err != nil {
		return fmt.Errorf("billing: clear default cards: %w", err)
	}

	res, err := s.cards.UpdateOne(ctx,
		bson.M{"_id": parsed, "organization_id": parsedOrg},
		bson.M{"$set": bson.M{"default": true, "updated_at": now}})
	if err != nil {
		return fmt.Errorf("billing: make card default: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteCard(ctx context.Context, orgID, cardID string) error {
	parsedOrg, err := storage.ObjectID(orgID)
	if err != nil {
		return err
	}
	parsed, err := storage.ObjectID(cardID)
	if err != nil {
		return err
	}

	res, err := s.cards.DeleteOne(ctx, bson.M{"_id": parsed, "organization_id": parsedOrg})
	if err != nil {
		return fmt.Errorf("billing: delete card: %w", err)
	}
	if res.DeletedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) TouchCard(ctx context.Context, cardID string, now time.Time) error {
	parsed, err := storage.ObjectID(cardID)
	if err != nil {
		return err
	}

	if _, err := s.cards.UpdateOne(ctx,
		bson.M{"_id": parsed},
		bson.M{"$set": bson.M{"last_used_at": now, "updated_at": now}}); err != nil {
		return fmt.Errorf("billing: touch card: %w", err)
	}
	return nil
}

func (s *Store) CountCards(ctx context.Context) (int64, error) {
	total, err := s.cards.CountDocuments(ctx, bson.M{})
	if err != nil {
		return 0, fmt.Errorf("billing: count cards: %w", err)
	}
	return total, nil
}

func (s *Store) CreateCardCharge(ctx context.Context, charge *CardCharge) error {
	id, err := storage.ObjectID(charge.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(charge.OrganizationID)
	if err != nil {
		return err
	}
	doc := cardChargeDoc{
		ID:             id,
		OrganizationID: orgID,
		Provider:       charge.Provider,
		TransactionID:  charge.TransactionID,
		Status:         string(charge.Status),
		Purpose:        string(charge.Purpose),
		Initiator:      string(charge.Initiator),
		AmountCents:    charge.AmountCents,
		Currency:       charge.Currency,
		AppliedCents:   charge.AppliedCents,
		ReasonCode:     charge.ReasonCode,
		Reason:         charge.Reason,
		Message:        charge.Message,
		Active:         charge.Active,
		NeedsReview:    charge.NeedsReview,
		ReviewReason:   charge.ReviewReason,
		SaveCard:       charge.SaveCard,
		PhoneSealed:    charge.sealedPhone,
		CreatedAt:      charge.CreatedAt,
		UpdatedAt:      charge.UpdatedAt,
	}
	if charge.InvoiceID != "" {
		invoiceID, err := storage.ObjectID(charge.InvoiceID)
		if err != nil {
			return err
		}
		doc.InvoiceID = &invoiceID
	}
	if charge.CardID != "" {
		cardID, err := storage.ObjectID(charge.CardID)
		if err != nil {
			return err
		}
		doc.CardID = &cardID
	}

	if _, err := s.cardCharges.InsertOne(ctx, doc); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("billing: create card charge: %w", err)
	}
	return nil
}

func (s *Store) CardChargeByID(ctx context.Context, id string) (*CardCharge, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d cardChargeDoc
	if err := s.cardCharges.FindOne(ctx, bson.M{"_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "card charge by id")
	}
	return d.toModel(), nil
}

func (s *Store) CardChargeByTransaction(ctx context.Context, provider string, transactionID int64) (*CardCharge, error) {
	var d cardChargeDoc
	err := s.cardCharges.FindOne(ctx, bson.M{
		"provider":       provider,
		"transaction_id": transactionID,
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "card charge by transaction")
	}
	return d.toModel(), nil
}

func (s *Store) ActiveCardCharge(ctx context.Context, invoiceID string) (*CardCharge, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	var d cardChargeDoc
	err = s.cardCharges.FindOne(ctx, bson.M{"invoice_id": parsed, "active": true}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "active card charge")
	}
	return d.toModel(), nil
}

func (s *Store) LatestCardCharge(ctx context.Context, invoiceID string) (*CardCharge, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	var d cardChargeDoc
	err = s.cardCharges.FindOne(ctx,
		bson.M{"invoice_id": parsed, "purpose": string(PurposePayment)},
		options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "latest card charge")
	}
	return d.toModel(), nil
}

func (s *Store) CardChargeUnderReview(ctx context.Context, invoiceID string) (*CardCharge, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	var d cardChargeDoc
	err = s.cardCharges.FindOne(ctx, bson.M{"invoice_id": parsed, "needs_review": true}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "card charge under review")
	}
	return d.toModel(), nil
}

type CardChargeUpdate struct {
	TransactionID int64
	Status        cardpay.Status
	ReasonCode    int
	Reason        string
	Message       string
	Active        bool
	NeedsReview   bool
	ReviewReason  string
	Now           time.Time
}

func (s *Store) MarkCardChargeForReview(ctx context.Context, id, reason string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.cardCharges.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"needs_review":  true,
		"review_reason": reason,
		"active":        false,
		"updated_at":    now,
		"checked_at":    now,
	}}); err != nil {
		return fmt.Errorf("billing: mark card charge for review: %w", err)
	}
	return nil
}

func (s *Store) SaveCardChargeUpdate(ctx context.Context, id string, upd CardChargeUpdate) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	set := bson.M{
		"status":       string(upd.Status),
		"active":       upd.Active,
		"needs_review": upd.NeedsReview,
		"updated_at":   upd.Now,
		"checked_at":   upd.Now,
	}
	unset := bson.M{}

	if upd.TransactionID > 0 {
		set["transaction_id"] = upd.TransactionID
	}
	if upd.ReasonCode > 0 {
		set["reason_code"] = upd.ReasonCode
	}
	if upd.Reason != "" {
		set["reason"] = upd.Reason
	}
	if upd.Message != "" {
		set["message"] = upd.Message
	}
	if upd.ReviewReason != "" {
		set["review_reason"] = upd.ReviewReason
	} else {
		unset["review_reason"] = ""
	}

	change := bson.M{"$set": set}
	if len(unset) > 0 {
		change["$unset"] = unset
	}

	res, err := s.cardCharges.UpdateOne(ctx, bson.M{"_id": parsed}, change)
	if err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("billing: save card charge update: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) SetCardChargeApplied(ctx context.Context, id string, applied int64) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.cardCharges.UpdateOne(ctx,
		bson.M{"_id": parsed, "applied_cents": bson.M{"$lt": applied}},
		bson.M{"$set": bson.M{"applied_cents": applied}}); err != nil {
		return fmt.Errorf("billing: set card charge applied: %w", err)
	}
	return nil
}

func (s *Store) DeactivateCardCharges(ctx context.Context, invoiceIDs []string, now time.Time) error {
	parsed := make(bson.A, 0, len(invoiceIDs))
	for _, id := range invoiceIDs {
		objectID, err := storage.ObjectID(id)
		if err != nil {
			return err
		}
		parsed = append(parsed, objectID)
	}
	if len(parsed) == 0 {
		return nil
	}

	if _, err := s.cardCharges.UpdateMany(ctx,
		bson.M{"invoice_id": bson.M{"$in": parsed}, "active": true},
		bson.M{"$set": bson.M{"active": false, "updated_at": now}}); err != nil {
		return fmt.Errorf("billing: deactivate card charges: %w", err)
	}
	return nil
}

func finalCardStatuses() bson.A {
	final := bson.A{}
	for _, status := range []cardpay.Status{
		cardpay.StatusCompleted, cardpay.StatusCancelled, cardpay.StatusDeclined,
	} {
		final = append(final, string(status))
	}
	return final
}

func cardCreditedNothing() bson.M {
	return bson.M{
		"status":        string(cardpay.StatusCompleted),
		"invoice_id":    bson.M{"$type": "objectId"},
		"applied_cents": bson.M{"$not": bson.M{"$gt": int64(0)}},
	}
}

func (s *Store) ListPollableCardCharges(ctx context.Context, bornAfter time.Time, limit int) ([]CardCharge, error) {
	cur, err := s.cardCharges.Find(ctx,
		bson.M{
			"transaction_id": bson.M{"$gt": int64(0)},
			"needs_review":   bson.M{"$ne": true},
			"created_at":     bson.M{"$gt": bornAfter},
			"$or": bson.A{
				bson.M{"status": bson.M{"$nin": finalCardStatuses()}},
				cardCreditedNothing(),
			},
		},
		options.Find().SetSort(bson.D{{Key: "checked_at", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list pollable card charges: %w", err)
	}
	return decodeCardCharges(ctx, cur)
}

func (s *Store) TouchCardCharge(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.cardCharges.UpdateOne(ctx,
		bson.M{"_id": parsed},
		bson.M{"$set": bson.M{"checked_at": now}}); err != nil {
		return fmt.Errorf("billing: touch card charge: %w", err)
	}
	return nil
}

func (s *Store) ListReviewedCardCharges(ctx context.Context, limit int) ([]CardCharge, error) {
	cur, err := s.cardCharges.Find(ctx,
		bson.M{
			"review_reason": bson.M{"$exists": true, "$ne": ""},
			"needs_review":  bson.M{"$ne": true},
		},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list reviewed card charges: %w", err)
	}
	return decodeCardCharges(ctx, cur)
}

func (s *Store) ClearCardChargeReview(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.cardCharges.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{
		"$unset": bson.M{"review_reason": ""},
		"$set":   bson.M{"updated_at": now, "checked_at": now},
	}); err != nil {
		return fmt.Errorf("billing: clear card charge review: %w", err)
	}
	return nil
}

func (s *Store) ListUnresolvedCardCharges(ctx context.Context, bornBefore time.Time,
	limit int) ([]CardCharge, error) {

	cur, err := s.cardCharges.Find(ctx,
		bson.M{
			"active":         true,
			"transaction_id": bson.M{"$not": bson.M{"$gt": int64(0)}},
			"invoice_id":     bson.M{"$type": "objectId"},
			"created_at":     bson.M{"$lte": bornBefore},
		},
		options.Find().SetSort(bson.D{{Key: "checked_at", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list unresolved card charges: %w", err)
	}
	return decodeCardCharges(ctx, cur)
}

func (s *Store) UnsettledCardCharges(ctx context.Context, invoiceID string) (int64, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return 0, err
	}

	count, err := s.cardCharges.CountDocuments(ctx, bson.M{
		"invoice_id": parsed,
		"$or": bson.A{
			bson.M{"active": true},
			bson.M{"needs_review": true},
			bson.M{"status": bson.M{"$nin": finalCardStatuses()}},
			cardCreditedNothing(),
		},
	})
	if err != nil {
		return 0, fmt.Errorf("billing: count unsettled card charges: %w", err)
	}
	return count, nil
}

func (s *Store) ExpireStaleCardCharges(ctx context.Context, bornBefore, now time.Time) ([]CardCharge, error) {
	filter := bson.M{"active": true, "created_at": bson.M{"$lte": bornBefore}}

	cur, err := s.cardCharges.Find(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("billing: list stale card charges: %w", err)
	}
	stale, err := decodeCardCharges(ctx, cur)
	if err != nil {
		return nil, err
	}
	if len(stale) == 0 {
		return nil, nil
	}

	if _, err := s.cardCharges.UpdateMany(ctx, filter,
		bson.M{"$set": bson.M{"active": false, "updated_at": now}}); err != nil {
		return nil, fmt.Errorf("billing: expire stale card charges: %w", err)
	}
	return stale, nil
}

func (s *Store) ListCardChargesForReview(ctx context.Context, limit int) ([]CardCharge, error) {
	cur, err := s.cardCharges.Find(ctx,
		bson.M{"needs_review": true},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list card charges for review: %w", err)
	}
	return decodeCardCharges(ctx, cur)
}

func (s *Store) AutoChargeAttempts(ctx context.Context, invoiceID string) (int, time.Time, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return 0, time.Time{}, err
	}

	filter := bson.M{"invoice_id": parsed, "initiator": string(ByMerchant)}

	total, err := s.cardCharges.CountDocuments(ctx, filter)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("billing: count auto charges: %w", err)
	}
	if total == 0 {
		return 0, time.Time{}, nil
	}

	var d cardChargeDoc
	err = s.cardCharges.FindOne(ctx, filter,
		options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}),
	).Decode(&d)
	if err != nil {
		return 0, time.Time{}, storage.Decoded(err, "last auto charge")
	}
	return int(total), d.CreatedAt, nil
}

func decodeCardCharges(ctx context.Context, cur *mongo.Cursor) ([]CardCharge, error) {
	var docs []cardChargeDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode card charges: %w", err)
	}

	charges := make([]CardCharge, 0, len(docs))
	for _, d := range docs {
		charges = append(charges, *d.toModel())
	}
	return charges, nil
}
