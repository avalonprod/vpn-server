package billing

import (
	"context"
	"fmt"
	"math"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

func (s *Store) ListPlans(ctx context.Context) ([]Plan, error) {
	cur, err := s.plans.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{
		{Key: "seats", Value: 1},
		{Key: "price_cents", Value: 1},
		{Key: "_id", Value: 1},
	}))
	if err != nil {
		return nil, fmt.Errorf("billing: list plans: %w", err)
	}

	var raws []bson.Raw
	if err := cur.All(ctx, &raws); err != nil {
		return nil, fmt.Errorf("billing: decode plans: %w", err)
	}

	plans := make([]Plan, 0, len(raws))
	for _, raw := range raws {
		plans = append(plans, planFrom(raw))
	}
	return plans, nil
}

func (s *Store) Plan(ctx context.Context, id string) (Plan, error) {
	var raw bson.Raw
	if err := s.plans.FindOne(ctx, bson.M{"_id": id}).Decode(&raw); err != nil {
		return Plan{}, storage.Decoded(err, "get plan")
	}
	return planFrom(raw), nil
}

func (s *Store) PlanIDsInUse(ctx context.Context) ([]string, error) {
	values, err := s.subscriptions.Distinct(ctx, "plan_id", bson.M{
		"status": bson.M{"$in": bson.A{
			string(StatusPending), string(StatusActive), string(StatusPastDue),
		}},
	}).Raw()
	if err != nil {
		return nil, fmt.Errorf("billing: plans in use: %w", err)
	}

	elements, err := values.Values()
	if err != nil {
		return nil, fmt.Errorf("billing: plans in use: %w", err)
	}

	ids := make([]string, 0, len(elements))
	for _, value := range elements {
		if id, ok := value.StringValueOK(); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func planFrom(raw bson.Raw) Plan {
	id, _ := rawString(raw, "_id")
	name, _ := rawString(raw, "name")
	currency, _ := rawString(raw, "currency")
	interval, _ := rawString(raw, "interval")
	seats, _ := rawInt(raw, "seats")
	price, _ := rawInt(raw, "price_cents")
	archived, _ := rawBool(raw, "archived")
	createdAt, _ := rawTime(raw, "created_at")
	updatedAt, _ := rawTime(raw, "updated_at")

	return Plan{
		ID:         id,
		Name:       name,
		Seats:      int(seats),
		PriceCents: price,
		Currency:   currency,
		Interval:   Interval(interval),
		Archived:   archived,
		CreatedAt:  createdAt,
		UpdatedAt:  updatedAt,
	}
}

func lookup(raw bson.Raw, field string) (bson.RawValue, bool) {
	value, err := raw.LookupErr(field)
	if err != nil {
		return bson.RawValue{}, false
	}
	return value, true
}

func rawString(raw bson.Raw, field string) (string, bool) {
	value, ok := lookup(raw, field)
	if !ok {
		return "", false
	}
	return value.StringValueOK()
}

func rawBool(raw bson.Raw, field string) (bool, bool) {
	value, ok := lookup(raw, field)
	if !ok {
		return false, false
	}
	return value.BooleanOK()
}

func rawTime(raw bson.Raw, field string) (time.Time, bool) {
	value, ok := lookup(raw, field)
	if !ok {
		return time.Time{}, false
	}
	at, ok := value.TimeOK()
	if !ok {
		return time.Time{}, false
	}
	return at.UTC(), true
}

func rawInt(raw bson.Raw, field string) (int64, bool) {
	value, ok := lookup(raw, field)
	if !ok {
		return 0, false
	}

	switch value.Type {
	case bson.TypeInt32:
		number, ok := value.Int32OK()
		return int64(number), ok
	case bson.TypeInt64:
		return value.Int64OK()
	case bson.TypeDouble:
		number, ok := value.DoubleOK()
		if !ok || number != math.Trunc(number) || math.Abs(number) > math.MaxInt64 {
			return 0, false
		}
		return int64(number), true
	}
	return 0, false
}
