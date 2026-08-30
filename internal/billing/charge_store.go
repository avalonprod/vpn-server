package billing

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/cryptopay"
	"github.com/spaceszone/vpn-server/internal/storage"
)

type chargeDoc struct {
	ID             bson.ObjectID `bson:"_id"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	InvoiceID      bson.ObjectID `bson:"invoice_id"`

	Provider          string `bson:"provider"`
	ProviderPaymentID string `bson:"provider_payment_id"`
	ParentPaymentID   string `bson:"parent_payment_id,omitempty"`
	Status            string `bson:"status"`

	Address      string `bson:"address"`
	Amount       string `bson:"amount"`
	Currency     string `bson:"currency"`
	Network      string `bson:"network,omitempty"`
	ActuallyPaid string `bson:"actually_paid"`

	PriceCents    int64  `bson:"price_cents"`
	PriceCurrency string `bson:"price_currency"`
	AppliedCents  int64  `bson:"applied_cents"`

	Active       bool   `bson:"active"`
	NeedsReview  bool   `bson:"needs_review"`
	ReviewReason string `bson:"review_reason,omitempty"`

	ExpiresAt *time.Time `bson:"expires_at,omitempty"`
	CreatedAt time.Time  `bson:"created_at"`
	UpdatedAt time.Time  `bson:"updated_at"`
	CheckedAt *time.Time `bson:"checked_at,omitempty"`
}

func (d chargeDoc) toModel() *Charge {
	charge := &Charge{
		ID:                d.ID.Hex(),
		OrganizationID:    d.OrganizationID.Hex(),
		InvoiceID:         d.InvoiceID.Hex(),
		Provider:          d.Provider,
		ProviderPaymentID: d.ProviderPaymentID,
		ParentPaymentID:   d.ParentPaymentID,
		Status:            cryptopay.Status(d.Status),
		Address:           d.Address,
		Amount:            d.Amount,
		Currency:          d.Currency,
		Network:           d.Network,
		ActuallyPaid:      d.ActuallyPaid,
		PriceCents:        d.PriceCents,
		PriceCurrency:     d.PriceCurrency,
		AppliedCents:      d.AppliedCents,
		Active:            d.Active,
		NeedsReview:       d.NeedsReview,
		ReviewReason:      d.ReviewReason,
		CreatedAt:         d.CreatedAt,
		UpdatedAt:         d.UpdatedAt,
	}
	if d.ExpiresAt != nil {
		charge.ExpiresAt = *d.ExpiresAt
	}
	if d.CheckedAt != nil {
		charge.CheckedAt = *d.CheckedAt
	}
	return charge
}

func (s *Store) ensureChargeIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.charges, "charge", []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "provider", Value: 1}, {Key: "provider_payment_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetName("provider_1_provider_payment_id_1"),
		},
		{
			Keys: bson.D{{Key: "invoice_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"active": true}).
				SetName("invoice_id_1"),
		},
	})
}

func (s *Store) CreateCharge(ctx context.Context, charge *Charge) error {
	id, err := storage.ObjectID(charge.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(charge.OrganizationID)
	if err != nil {
		return err
	}
	invoiceID, err := storage.ObjectID(charge.InvoiceID)
	if err != nil {
		return err
	}

	doc := chargeDoc{
		ID:                id,
		OrganizationID:    orgID,
		InvoiceID:         invoiceID,
		Provider:          charge.Provider,
		ProviderPaymentID: charge.ProviderPaymentID,
		ParentPaymentID:   charge.ParentPaymentID,
		Status:            string(charge.Status),
		Address:           charge.Address,
		Amount:            charge.Amount,
		Currency:          charge.Currency,
		Network:           charge.Network,
		ActuallyPaid:      charge.ActuallyPaid,
		PriceCents:        charge.PriceCents,
		PriceCurrency:     charge.PriceCurrency,
		AppliedCents:      charge.AppliedCents,
		Active:            charge.Active,
		NeedsReview:       charge.NeedsReview,
		ReviewReason:      charge.ReviewReason,
		CreatedAt:         charge.CreatedAt,
		UpdatedAt:         charge.UpdatedAt,
	}
	if !charge.ExpiresAt.IsZero() {
		expires := charge.ExpiresAt
		doc.ExpiresAt = &expires
	}

	if _, err := s.charges.InsertOne(ctx, doc); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("billing: create charge: %w", err)
	}
	return nil
}

func (s *Store) ChargeByPaymentID(ctx context.Context, provider, paymentID string) (*Charge, error) {
	var d chargeDoc
	err := s.charges.FindOne(ctx, bson.M{
		"provider":            provider,
		"provider_payment_id": paymentID,
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "charge by payment id")
	}
	return d.toModel(), nil
}

func (s *Store) ActiveCharge(ctx context.Context, invoiceID string) (*Charge, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	var d chargeDoc
	err = s.charges.FindOne(ctx, bson.M{"invoice_id": parsed, "active": true}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "active charge")
	}
	return d.toModel(), nil
}

func (s *Store) LatestCharge(ctx context.Context, invoiceID string) (*Charge, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	var d chargeDoc
	err = s.charges.FindOne(ctx,
		bson.M{"invoice_id": parsed},
		options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "latest charge")
	}
	return d.toModel(), nil
}

func (s *Store) ChargeUnderReview(ctx context.Context, invoiceID string) (*Charge, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	var d chargeDoc
	err = s.charges.FindOne(ctx, bson.M{"invoice_id": parsed, "needs_review": true}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "charge under review")
	}
	return d.toModel(), nil
}

type ChargeUpdate struct {
	Status          cryptopay.Status
	ParentPaymentID string
	ActuallyPaid    string
	Active          bool
	NeedsReview     bool
	ReviewReason    string
	ExpiresAt       time.Time
	Now             time.Time
}

func (s *Store) MarkChargeForReview(ctx context.Context, id, reason string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.charges.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"needs_review":  true,
		"review_reason": reason,
		"active":        false,
		"updated_at":    now,
		"checked_at":    now,
	}}); err != nil {
		return fmt.Errorf("billing: mark charge for review: %w", err)
	}
	return nil
}

func (s *Store) SaveChargeUpdate(ctx context.Context, id string, upd ChargeUpdate) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	set := bson.M{
		"status":        string(upd.Status),
		"actually_paid": upd.ActuallyPaid,
		"active":        upd.Active,
		"needs_review":  upd.NeedsReview,
		"updated_at":    upd.Now,
		"checked_at":    upd.Now,
	}
	unset := bson.M{}

	if upd.ParentPaymentID != "" {
		set["parent_payment_id"] = upd.ParentPaymentID
	}
	if upd.ReviewReason != "" {
		set["review_reason"] = upd.ReviewReason
	} else {
		unset["review_reason"] = ""
	}
	if !upd.ExpiresAt.IsZero() {
		set["expires_at"] = upd.ExpiresAt
	}

	change := bson.M{"$set": set}
	if len(unset) > 0 {
		change["$unset"] = unset
	}

	if _, err := s.charges.UpdateOne(ctx, bson.M{"_id": parsed}, change); err != nil {
		return fmt.Errorf("billing: save charge update: %w", err)
	}
	return nil
}

func (s *Store) SetChargeApplied(ctx context.Context, id string, applied int64) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.charges.UpdateOne(ctx,
		bson.M{"_id": parsed, "applied_cents": bson.M{"$lt": applied}},
		bson.M{"$set": bson.M{"applied_cents": applied}}); err != nil {
		return fmt.Errorf("billing: set charge applied: %w", err)
	}
	return nil
}

func (s *Store) DeactivateCharges(ctx context.Context, invoiceIDs []string, now time.Time) error {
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

	if _, err := s.charges.UpdateMany(ctx,
		bson.M{"invoice_id": bson.M{"$in": parsed}, "active": true},
		bson.M{"$set": bson.M{"active": false, "updated_at": now}}); err != nil {
		return fmt.Errorf("billing: deactivate charges: %w", err)
	}
	return nil
}

func (s *Store) ListActiveCharges(ctx context.Context, limit int) ([]Charge, error) {
	cur, err := s.charges.Find(ctx,
		bson.M{"active": true},
		options.Find().SetSort(bson.D{{Key: "checked_at", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list active charges: %w", err)
	}
	return decodeCharges(ctx, cur)
}

func creditedNothing() bson.M {
	return bson.M{
		"status": bson.M{"$in": bson.A{
			string(cryptopay.StatusFinished), string(cryptopay.StatusPartiallyPaid),
		}},
		"applied_cents": bson.M{"$not": bson.M{"$gt": int64(0)}},
	}
}

func (s *Store) ListPollableCharges(ctx context.Context, bornAfter time.Time, limit int) ([]Charge, error) {
	cur, err := s.charges.Find(ctx,
		bson.M{
			"needs_review": bson.M{"$ne": true},
			"created_at":   bson.M{"$gt": bornAfter},
			"$or": bson.A{
				bson.M{"status": bson.M{"$nin": settledCryptoStatuses()}},
				creditedNothing(),
			},
		},
		options.Find().SetSort(bson.D{{Key: "checked_at", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list pollable charges: %w", err)
	}
	return decodeCharges(ctx, cur)
}

func (s *Store) ListReviewedCharges(ctx context.Context, limit int) ([]Charge, error) {
	cur, err := s.charges.Find(ctx,
		bson.M{
			"review_reason": bson.M{"$exists": true, "$ne": ""},
			"needs_review":  bson.M{"$ne": true},
		},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list reviewed charges: %w", err)
	}
	return decodeCharges(ctx, cur)
}

func (s *Store) ClearChargeReview(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.charges.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{
		"$unset": bson.M{"review_reason": ""},
		"$set":   bson.M{"updated_at": now, "checked_at": now},
	}); err != nil {
		return fmt.Errorf("billing: clear charge review: %w", err)
	}
	return nil
}

func (s *Store) TouchCharge(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.charges.UpdateOne(ctx,
		bson.M{"_id": parsed},
		bson.M{"$set": bson.M{"checked_at": now}}); err != nil {
		return fmt.Errorf("billing: touch charge: %w", err)
	}
	return nil
}

func settledCryptoStatuses() bson.A {
	settled := bson.A{}
	for _, status := range []cryptopay.Status{
		cryptopay.StatusFinished, cryptopay.StatusPartiallyPaid,
		cryptopay.StatusFailed, cryptopay.StatusRefunded, cryptopay.StatusExpired,
	} {
		settled = append(settled, string(status))
	}
	return settled
}

func (s *Store) UnsettledCharges(ctx context.Context, invoiceID string) (int64, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return 0, err
	}

	count, err := s.charges.CountDocuments(ctx, bson.M{
		"invoice_id": parsed,
		"$or": bson.A{
			bson.M{"active": true},
			bson.M{"needs_review": true},
			bson.M{"status": bson.M{"$nin": settledCryptoStatuses()}},
			creditedNothing(),
		},
	})
	if err != nil {
		return 0, fmt.Errorf("billing: count unsettled charges: %w", err)
	}
	return count, nil
}

func (s *Store) ExpireStaleCharges(ctx context.Context, bornBefore, now time.Time) ([]Charge, error) {
	filter := bson.M{"active": true, "created_at": bson.M{"$lte": bornBefore}}

	cur, err := s.charges.Find(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("billing: list stale charges: %w", err)
	}
	stale, err := decodeCharges(ctx, cur)
	if err != nil {
		return nil, err
	}
	if len(stale) == 0 {
		return nil, nil
	}

	if _, err := s.charges.UpdateMany(ctx, filter,
		bson.M{"$set": bson.M{
			"status":     string(cryptopay.StatusExpired),
			"active":     false,
			"updated_at": now,
		}}); err != nil {
		return nil, fmt.Errorf("billing: expire stale charges: %w", err)
	}
	return stale, nil
}

func (s *Store) ListChargesForReview(ctx context.Context, limit int) ([]Charge, error) {
	cur, err := s.charges.Find(ctx,
		bson.M{"needs_review": true},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list charges for review: %w", err)
	}
	return decodeCharges(ctx, cur)
}

func decodeCharges(ctx context.Context, cur *mongo.Cursor) ([]Charge, error) {
	var docs []chargeDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode charges: %w", err)
	}

	charges := make([]Charge, 0, len(docs))
	for _, d := range docs {
		charges = append(charges, *d.toModel())
	}
	return charges, nil
}
