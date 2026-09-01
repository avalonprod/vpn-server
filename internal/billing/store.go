package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type subscriptionDoc struct {
	ID             bson.ObjectID `bson:"_id"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	PlanID         string        `bson:"plan_id"`
	NextPlanID     string        `bson:"next_plan_id,omitempty"`
	Seats          int           `bson:"seats,omitempty"`
	PaymentMethod  string        `bson:"payment_method"`
	Status         string        `bson:"status"`
	AutoRenew      bool          `bson:"auto_renew"`

	CancelAtPeriodEnd  bool       `bson:"cancel_at_period_end"`
	TrialEndsAt        *time.Time `bson:"trial_ends_at,omitempty"`
	CurrentPeriodStart *time.Time `bson:"current_period_start,omitempty"`
	CurrentPeriodEnd   *time.Time `bson:"current_period_end,omitempty"`
	AccessUntil        *time.Time `bson:"access_until,omitempty"`

	CreatedAt time.Time `bson:"created_at"`
	UpdatedAt time.Time `bson:"updated_at"`
}

func (d subscriptionDoc) toModel() *Subscription {
	sub := &Subscription{
		ID:                d.ID.Hex(),
		OrganizationID:    d.OrganizationID.Hex(),
		PlanID:            d.PlanID,
		NextPlanID:        d.NextPlanID,
		Seats:             d.Seats,
		PaymentMethod:     PaymentMethod(d.PaymentMethod),
		Status:            SubscriptionStatus(d.Status),
		AutoRenew:         d.AutoRenew,
		CancelAtPeriodEnd: d.CancelAtPeriodEnd,
		CreatedAt:         d.CreatedAt,
		UpdatedAt:         d.UpdatedAt,
	}
	if d.CurrentPeriodStart != nil {
		sub.CurrentPeriodStart = *d.CurrentPeriodStart
	}
	if d.TrialEndsAt != nil {
		sub.TrialEndsAt = *d.TrialEndsAt
	}
	if d.CurrentPeriodEnd != nil {
		sub.CurrentPeriodEnd = *d.CurrentPeriodEnd
	}
	if d.AccessUntil != nil {
		sub.AccessUntil = *d.AccessUntil
	}
	return sub
}

type invoiceDoc struct {
	ID             bson.ObjectID `bson:"_id"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	SubscriptionID bson.ObjectID `bson:"subscription_id"`
	PlanID         string        `bson:"plan_id"`
	Seats          int           `bson:"seats,omitempty"`
	AmountCents    int64         `bson:"amount_cents"`
	Currency       string        `bson:"currency"`
	Status         string        `bson:"status"`

	PeriodStart time.Time `bson:"period_start"`
	PeriodEnd   time.Time `bson:"period_end"`
	DueAt       time.Time `bson:"due_at"`

	CreatedAt time.Time  `bson:"created_at"`
	PaidAt    *time.Time `bson:"paid_at,omitempty"`
	AppliedAt *time.Time `bson:"applied_at,omitempty"`
}

func (d invoiceDoc) toModel() *Invoice {
	return &Invoice{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		SubscriptionID: d.SubscriptionID.Hex(),
		PlanID:         d.PlanID,
		Seats:          d.Seats,
		AmountCents:    d.AmountCents,
		Currency:       d.Currency,
		Status:         InvoiceStatus(d.Status),
		PeriodStart:    d.PeriodStart,
		PeriodEnd:      d.PeriodEnd,
		DueAt:          d.DueAt,
		CreatedAt:      d.CreatedAt,
		PaidAt:         d.PaidAt,
		AppliedAt:      d.AppliedAt,
	}
}

type paymentDoc struct {
	ID                bson.ObjectID `bson:"_id"`
	InvoiceID         bson.ObjectID `bson:"invoice_id"`
	OrganizationID    bson.ObjectID `bson:"organization_id"`
	Provider          string        `bson:"provider"`
	ProviderPaymentID string        `bson:"provider_payment_id"`
	Status            string        `bson:"status"`
	AmountCents       int64         `bson:"amount_cents"`
	Currency          string        `bson:"currency"`

	CreatedAt time.Time  `bson:"created_at"`
	PaidAt    *time.Time `bson:"paid_at,omitempty"`
}

func (d paymentDoc) toModel() *Payment {
	return &Payment{
		ID:                d.ID.Hex(),
		InvoiceID:         d.InvoiceID.Hex(),
		OrganizationID:    d.OrganizationID.Hex(),
		Provider:          d.Provider,
		ProviderPaymentID: d.ProviderPaymentID,
		Status:            PaymentStatus(d.Status),
		AmountCents:       d.AmountCents,
		Currency:          d.Currency,
		CreatedAt:         d.CreatedAt,
		PaidAt:            d.PaidAt,
	}
}

type Store struct {
	plans         *mongo.Collection
	planRequests  *mongo.Collection
	subscriptions *mongo.Collection
	invoices      *mongo.Collection
	payments      *mongo.Collection
	charges       *mongo.Collection
	cards         *mongo.Collection
	cardCharges   *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{
		plans:         db.Collection("plans"),
		planRequests:  db.Collection("plan_requests"),
		subscriptions: db.Collection("subscriptions"),
		invoices:      db.Collection("invoices"),
		payments:      db.Collection("payments"),
		charges:       db.Collection("charges"),
		cards:         db.Collection("cards"),
		cardCharges:   db.Collection("card_charges"),
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	if err := storage.EnsureIndexes(ctx, s.subscriptions, "subscription", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "organization_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
	}); err != nil {
		return err
	}

	if err := storage.DropIndexes(ctx, s.invoices, "subscription_id_1_period_start_1"); err != nil {
		return err
	}
	if err := storage.EnsureIndexes(ctx, s.invoices, "invoice", []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "subscription_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"status": string(InvoiceOpen)}),
		},
	}); err != nil {
		return err
	}

	if err := storage.EnsureIndexes(ctx, s.payments, "payment", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "provider", Value: 1}, {Key: "provider_payment_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
	}); err != nil {
		return err
	}

	if err := s.ensurePlanRequestIndexes(ctx); err != nil {
		return err
	}
	if err := s.ensureChargeIndexes(ctx); err != nil {
		return err
	}
	return s.ensureCardIndexes(ctx)
}

func (s *Store) CreateSubscription(ctx context.Context, sub *Subscription) error {
	id, err := storage.ObjectID(sub.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(sub.OrganizationID)
	if err != nil {
		return err
	}

	_, err = s.subscriptions.InsertOne(ctx, subscriptionDoc{
		ID:                id,
		OrganizationID:    orgID,
		PlanID:            sub.PlanID,
		PaymentMethod:     string(sub.PaymentMethod),
		Status:            string(sub.Status),
		AutoRenew:         sub.AutoRenew,
		CancelAtPeriodEnd: sub.CancelAtPeriodEnd,
		CreatedAt:         sub.CreatedAt,
		UpdatedAt:         sub.UpdatedAt,
	})
	if storage.IsDuplicate(err) {
		return storage.ErrDuplicate
	}
	if err != nil {
		return fmt.Errorf("billing: create subscription: %w", err)
	}
	return nil
}

func (s *Store) GetSubscription(ctx context.Context, orgID string) (*Subscription, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	var d subscriptionDoc
	if err := s.subscriptions.FindOne(ctx, bson.M{"organization_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get subscription")
	}
	return d.toModel(), nil
}

func (s *Store) GetSubscriptionByID(ctx context.Context, id string) (*Subscription, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d subscriptionDoc
	if err := s.subscriptions.FindOne(ctx, bson.M{"_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get subscription by id")
	}
	return d.toModel(), nil
}

func (s *Store) CancelPending(ctx context.Context, subID string, now time.Time) (*Subscription, error) {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return nil, err
	}

	var d subscriptionDoc
	err = s.subscriptions.FindOneAndUpdate(ctx,
		bson.M{"_id": parsed, "status": string(StatusPending)},
		bson.M{"$set": bson.M{"status": string(StatusCanceled), "updated_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "cancel pending subscription")
	}
	return d.toModel(), nil
}

func (s *Store) SetCancelByOrg(ctx context.Context, orgID string, cancel bool, now time.Time) (*Subscription, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	var d subscriptionDoc
	err = s.subscriptions.FindOneAndUpdate(ctx,
		bson.M{"organization_id": parsed, "status": bson.M{"$in": bson.A{
			string(StatusActive), string(StatusPastDue),
		}}},
		bson.M{"$set": bson.M{"cancel_at_period_end": cancel, "updated_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "set cancel")
	}
	return d.toModel(), nil
}

func (s *Store) Restart(ctx context.Context, subID, planID string, method PaymentMethod, now time.Time) (*Subscription, error) {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return nil, err
	}

	var d subscriptionDoc
	err = s.subscriptions.FindOneAndUpdate(ctx,
		bson.M{"_id": parsed, "status": bson.M{"$in": bson.A{
			string(StatusPending), string(StatusCanceled), string(StatusExpired),
		}}},
		bson.M{
			"$set": bson.M{
				"plan_id":              planID,
				"payment_method":       string(method),
				"status":               string(StatusPending),
				"cancel_at_period_end": false,
				"updated_at":           now,
			},
			"$unset": bson.M{"next_plan_id": ""},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "restart subscription")
	}
	return d.toModel(), nil
}

func (s *Store) SetPaymentMethod(ctx context.Context, subID string, method PaymentMethod, now time.Time) error {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return err
	}

	if _, err := s.subscriptions.UpdateOne(ctx,
		bson.M{"_id": parsed, "payment_method": bson.M{"$ne": string(method)}},
		bson.M{"$set": bson.M{"payment_method": string(method), "updated_at": now}}); err != nil {
		return fmt.Errorf("billing: set payment method: %w", err)
	}
	return nil
}

func (s *Store) SetAutoRenew(ctx context.Context, orgID string, enabled bool, now time.Time) (*Subscription, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	var d subscriptionDoc
	err = s.subscriptions.FindOneAndUpdate(ctx,
		bson.M{"organization_id": parsed},
		bson.M{"$set": bson.M{"auto_renew": enabled, "updated_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "set auto renew")
	}
	return d.toModel(), nil
}

func (s *Store) StartTrial(ctx context.Context, subID string, seats int,
	trialEnd, now time.Time) (bool, error) {

	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return false, err
	}

	res, err := s.subscriptions.UpdateOne(ctx,
		bson.M{"_id": parsed, "trial_ends_at": bson.M{"$exists": false}},
		bson.M{"$set": bson.M{
			"status":        string(StatusActive),
			"seats":         seats,
			"trial_ends_at": trialEnd,
			"access_until":  trialEnd,
			"updated_at":    now,
		}})
	if err != nil {
		return false, fmt.Errorf("billing: start trial: %w", err)
	}
	return res.ModifiedCount > 0, nil
}

func (s *Store) Activate(ctx context.Context, subID, planID string, seats int,
	periodStart, periodEnd, accessUntil, now time.Time) (bool, error) {

	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return false, err
	}

	res, err := s.subscriptions.UpdateOne(ctx,
		bson.M{"_id": parsed, "$or": bson.A{
			bson.M{"current_period_end": bson.M{"$exists": false}},
			bson.M{"current_period_end": bson.M{"$lt": periodEnd}},
		}},
		bson.M{
			"$set": bson.M{
				"status":               string(StatusActive),
				"plan_id":              planID,
				"seats":                seats,
				"current_period_start": periodStart,
				"current_period_end":   periodEnd,
				"access_until":         accessUntil,
				"updated_at":           now,
			},
			"$unset": bson.M{"next_plan_id": ""},
		})
	if err != nil {
		return false, fmt.Errorf("billing: activate subscription: %w", err)
	}
	return res.ModifiedCount > 0, nil
}

func (s *Store) SetNextPlan(ctx context.Context, subID, planID string, now time.Time) (*Subscription, error) {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return nil, err
	}

	change := bson.M{"$set": bson.M{"updated_at": now}}
	if planID == "" {
		change["$unset"] = bson.M{"next_plan_id": ""}
	} else {
		change["$set"].(bson.M)["next_plan_id"] = planID
	}

	var d subscriptionDoc
	err = s.subscriptions.FindOneAndUpdate(ctx,
		bson.M{"_id": parsed, "status": bson.M{"$in": bson.A{
			string(StatusActive), string(StatusPastDue),
		}}},
		change,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "set next plan")
	}
	return d.toModel(), nil
}

func (s *Store) MarkCanceledDue(ctx context.Context, now time.Time) ([]Subscription, error) {
	return s.transition(ctx,
		bson.M{
			"status":               bson.M{"$in": bson.A{string(StatusActive), string(StatusPastDue)}},
			"cancel_at_period_end": true,
			"current_period_end":   bson.M{"$lt": now},
		},
		mongo.Pipeline{{{Key: "$set", Value: bson.M{
			"status":       string(StatusCanceled),
			"access_until": "$current_period_end",
			"updated_at":   now,
		}}}})
}

func (s *Store) MarkPastDue(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.subscriptions.UpdateMany(ctx,
		bson.M{
			"status":               string(StatusActive),
			"cancel_at_period_end": false,
			"current_period_end":   bson.M{"$lt": now},
		},
		bson.M{"$set": bson.M{"status": string(StatusPastDue), "updated_at": now}})
	if err != nil {
		return 0, fmt.Errorf("billing: mark past due: %w", err)
	}
	return res.ModifiedCount, nil
}

func (s *Store) MarkExpired(ctx context.Context, now time.Time) ([]Subscription, error) {
	return s.transition(ctx,
		bson.M{
			"status":       bson.M{"$in": bson.A{string(StatusActive), string(StatusPastDue)}},
			"access_until": bson.M{"$lt": now},
		},
		mongo.Pipeline{{{Key: "$set", Value: bson.M{
			"status":     string(StatusExpired),
			"updated_at": now,
		}}}})
}

func (s *Store) transition(ctx context.Context, filter bson.M, update mongo.Pipeline) ([]Subscription, error) {
	var moved []Subscription
	for {
		var d subscriptionDoc
		err := s.subscriptions.FindOneAndUpdate(ctx, filter, update,
			options.FindOneAndUpdate().SetReturnDocument(options.After),
		).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return moved, nil
		}
		if err != nil {
			return moved, fmt.Errorf("billing: transition: %w", err)
		}
		moved = append(moved, *d.toModel())
	}
}

func (s *Store) ListProjectable(ctx context.Context, after string, limit int) ([]Subscription, error) {
	filter := bson.M{"access_until": bson.M{"$exists": true}}
	if after != "" {
		parsed, err := storage.ObjectID(after)
		if err != nil {
			return nil, err
		}
		filter["_id"] = bson.M{"$gt": parsed}
	}

	cur, err := s.subscriptions.Find(ctx, filter,
		options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list projectable: %w", err)
	}
	return decodeSubscriptions(ctx, cur)
}

func (s *Store) ListRenewable(ctx context.Context, horizon time.Time) ([]Subscription, error) {
	cur, err := s.subscriptions.Find(ctx, bson.M{
		"status":               bson.M{"$in": bson.A{string(StatusActive), string(StatusPastDue)}},
		"cancel_at_period_end": false,
		"current_period_end":   bson.M{"$lt": horizon},
	})
	if err != nil {
		return nil, fmt.Errorf("billing: list renewable: %w", err)
	}
	return decodeSubscriptions(ctx, cur)
}

func decodeSubscriptions(ctx context.Context, cur *mongo.Cursor) ([]Subscription, error) {
	var docs []subscriptionDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode subscriptions: %w", err)
	}

	subs := make([]Subscription, 0, len(docs))
	for _, d := range docs {
		subs = append(subs, *d.toModel())
	}
	return subs, nil
}

func (s *Store) CreateInvoice(ctx context.Context, inv *Invoice) error {
	id, err := storage.ObjectID(inv.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(inv.OrganizationID)
	if err != nil {
		return err
	}
	subID, err := storage.ObjectID(inv.SubscriptionID)
	if err != nil {
		return err
	}

	_, err = s.invoices.InsertOne(ctx, invoiceDoc{
		ID:             id,
		OrganizationID: orgID,
		SubscriptionID: subID,
		PlanID:         inv.PlanID,
		Seats:          inv.Seats,
		AmountCents:    inv.AmountCents,
		Currency:       inv.Currency,
		Status:         string(inv.Status),
		PeriodStart:    inv.PeriodStart,
		PeriodEnd:      inv.PeriodEnd,
		DueAt:          inv.DueAt,
		CreatedAt:      inv.CreatedAt,
	})
	if storage.IsDuplicate(err) {
		return storage.ErrDuplicate
	}
	if err != nil {
		return fmt.Errorf("billing: create invoice: %w", err)
	}
	return nil
}

func (s *Store) GetInvoice(ctx context.Context, id string) (*Invoice, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d invoiceDoc
	if err := s.invoices.FindOne(ctx, bson.M{"_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get invoice")
	}
	return d.toModel(), nil
}

func (s *Store) OpenInvoice(ctx context.Context, subID string) (*Invoice, error) {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return nil, err
	}

	var d invoiceDoc
	err = s.invoices.FindOne(ctx,
		bson.M{"subscription_id": parsed, "status": string(InvoiceOpen)},
		options.FindOne().SetSort(bson.D{{Key: "created_at", Value: -1}}),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "open invoice")
	}
	return d.toModel(), nil
}

func (s *Store) InvoiceForPeriod(ctx context.Context, subID string, periodStart time.Time) (*Invoice, error) {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return nil, err
	}

	var d invoiceDoc
	err = s.invoices.FindOne(ctx, bson.M{
		"subscription_id": parsed,
		"period_start":    periodStart,
		"status":          bson.M{"$in": bson.A{string(InvoiceOpen), string(InvoicePaid)}},
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "invoice for period")
	}
	return d.toModel(), nil
}

func (s *Store) RepriceInvoice(ctx context.Context, id string, cents int64,
	currency string, now time.Time) (bool, error) {

	parsed, err := storage.ObjectID(id)
	if err != nil {
		return false, err
	}

	res, err := s.invoices.UpdateOne(ctx,
		bson.M{"_id": parsed, "status": string(InvoiceOpen), "applied_at": nil},
		mongo.Pipeline{{{Key: "$set", Value: bson.M{
			"previous_amount_cents": "$amount_cents",
			"previous_currency":     "$currency",
			"amount_cents":          cents,
			"currency":              currency,
			"repriced_at":           now,
		}}}})
	if err != nil {
		return false, fmt.Errorf("billing: reprice invoice: %w", err)
	}
	return res.MatchedCount > 0, nil
}

func (s *Store) MarkInvoicePaid(ctx context.Context, id string, now time.Time) (bool, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return false, err
	}

	res, err := s.invoices.UpdateOne(ctx,
		bson.M{"_id": parsed, "status": string(InvoiceOpen)},
		bson.M{"$set": bson.M{"status": string(InvoicePaid), "paid_at": now}})
	if err != nil {
		return false, fmt.Errorf("billing: mark invoice paid: %w", err)
	}
	return res.ModifiedCount > 0, nil
}

func (s *Store) MarkInvoiceApplied(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.invoices.UpdateOne(ctx,
		bson.M{"_id": parsed, "status": string(InvoicePaid)},
		bson.M{"$set": bson.M{"applied_at": now}}); err != nil {
		return fmt.Errorf("billing: mark invoice applied: %w", err)
	}
	return nil
}

func (s *Store) VoidOpenInvoices(ctx context.Context, subID string) ([]string, error) {
	parsed, err := storage.ObjectID(subID)
	if err != nil {
		return nil, err
	}

	filter := bson.M{"subscription_id": parsed, "status": string(InvoiceOpen)}

	cur, err := s.invoices.Find(ctx, filter, options.Find().SetProjection(bson.M{"_id": 1}))
	if err != nil {
		return nil, fmt.Errorf("billing: void invoices: %w", err)
	}

	var found []struct {
		ID bson.ObjectID `bson:"_id"`
	}
	if err := cur.All(ctx, &found); err != nil {
		return nil, fmt.Errorf("billing: void invoices: %w", err)
	}

	if _, err := s.invoices.UpdateMany(ctx, filter,
		bson.M{"$set": bson.M{"status": string(InvoiceVoid)}}); err != nil {
		return nil, fmt.Errorf("billing: void invoices: %w", err)
	}

	voided := make([]string, 0, len(found))
	for _, item := range found {
		voided = append(voided, item.ID.Hex())
	}
	return voided, nil
}

func (s *Store) ListOpenInvoices(ctx context.Context, limit int) ([]Invoice, error) {
	cur, err := s.invoices.Find(ctx,
		bson.M{"status": string(InvoiceOpen)},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list open invoices: %w", err)
	}
	return decodeInvoices(ctx, cur)
}

func (s *Store) ListVoidInvoices(ctx context.Context, limit int) ([]Invoice, error) {
	cur, err := s.invoices.Find(ctx,
		bson.M{"status": string(InvoiceVoid)},
		options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list void invoices: %w", err)
	}
	return decodeInvoices(ctx, cur)
}

func (s *Store) EverPaidInvoice(ctx context.Context, orgID string) (bool, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return false, err
	}

	count, err := s.invoices.CountDocuments(ctx,
		bson.M{"organization_id": parsed, "status": string(InvoicePaid)},
		options.Count().SetLimit(1))
	if err != nil {
		return false, fmt.Errorf("billing: count paid invoices: %w", err)
	}
	return count > 0, nil
}

func (s *Store) ListPaidInvoices(ctx context.Context, limit int) ([]Invoice, error) {
	cur, err := s.invoices.Find(ctx,
		bson.M{"status": string(InvoicePaid)},
		options.Find().SetSort(bson.D{{Key: "_id", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list paid invoices: %w", err)
	}
	return decodeInvoices(ctx, cur)
}

func (s *Store) ListUnappliedInvoices(ctx context.Context, limit int) ([]Invoice, error) {
	cur, err := s.invoices.Find(ctx,
		bson.M{"status": string(InvoicePaid), "applied_at": bson.M{"$exists": false}},
		options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list unapplied invoices: %w", err)
	}
	return decodeInvoices(ctx, cur)
}

func (s *Store) ListInvoices(ctx context.Context, orgID string, limit int) ([]Invoice, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.invoices.Find(ctx,
		bson.M{"organization_id": parsed},
		options.Find().
			SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
			SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list invoices: %w", err)
	}
	return decodeInvoices(ctx, cur)
}

func decodeInvoices(ctx context.Context, cur *mongo.Cursor) ([]Invoice, error) {
	var docs []invoiceDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode invoices: %w", err)
	}

	invoices := make([]Invoice, 0, len(docs))
	for _, d := range docs {
		invoices = append(invoices, *d.toModel())
	}
	return invoices, nil
}

func (s *Store) UpsertPayment(ctx context.Context, p *Payment) (bool, error) {
	id, err := storage.ObjectID(p.ID)
	if err != nil {
		return false, err
	}
	invoiceID, err := storage.ObjectID(p.InvoiceID)
	if err != nil {
		return false, err
	}
	orgID, err := storage.ObjectID(p.OrganizationID)
	if err != nil {
		return false, err
	}

	_, err = s.payments.InsertOne(ctx, paymentDoc{
		ID:                id,
		InvoiceID:         invoiceID,
		OrganizationID:    orgID,
		Provider:          p.Provider,
		ProviderPaymentID: p.ProviderPaymentID,
		Status:            string(p.Status),
		AmountCents:       p.AmountCents,
		Currency:          p.Currency,
		CreatedAt:         p.CreatedAt,
		PaidAt:            p.PaidAt,
	})
	if err == nil {
		return true, nil
	}
	if !storage.IsDuplicate(err) {
		return false, fmt.Errorf("billing: create payment: %w", err)
	}

	var existing paymentDoc
	err = s.payments.FindOne(ctx, bson.M{
		"provider":            p.Provider,
		"provider_payment_id": p.ProviderPaymentID,
	}).Decode(&existing)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("billing: read payment: %w", err)
	}
	if existing.InvoiceID != invoiceID {
		return false, fmt.Errorf("billing: payment %s/%s belongs to invoice %s, not %s: %w",
			p.Provider, p.ProviderPaymentID, existing.InvoiceID.Hex(), p.InvoiceID,
			ErrPaymentOnAnotherInvoice)
	}

	res, err := s.payments.UpdateOne(ctx,
		bson.M{
			"provider":            p.Provider,
			"provider_payment_id": p.ProviderPaymentID,
			"invoice_id":          invoiceID,
			"amount_cents":        bson.M{"$lt": p.AmountCents},
		},
		bson.M{"$set": bson.M{"amount_cents": p.AmountCents, "paid_at": p.PaidAt}})
	if err != nil {
		return false, fmt.Errorf("billing: raise payment amount: %w", err)
	}
	return res.ModifiedCount > 0, nil
}

func (s *Store) ListPayments(ctx context.Context, invoiceID string) ([]Payment, error) {
	parsed, err := storage.ObjectID(invoiceID)
	if err != nil {
		return nil, err
	}

	cur, err := s.payments.Find(ctx,
		bson.M{"invoice_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("billing: list payments: %w", err)
	}

	var docs []paymentDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode payments: %w", err)
	}

	payments := make([]Payment, 0, len(docs))
	for _, d := range docs {
		payments = append(payments, *d.toModel())
	}
	return payments, nil
}

func (s *Store) PaidTotal(ctx context.Context, invoiceID string) (int64, error) {
	payments, err := s.ListPayments(ctx, invoiceID)
	if err != nil {
		return 0, err
	}

	var total int64
	for i := range payments {
		switch payments[i].Status {
		case PaymentSucceeded:
			total += payments[i].AmountCents
		case PaymentRefunded:
			total -= payments[i].AmountCents
		}
	}
	if total < 0 {
		total = 0
	}
	return total, nil
}
