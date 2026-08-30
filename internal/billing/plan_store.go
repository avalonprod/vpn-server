package billing

import (
	"context"
	"fmt"
	"math"
	"strings"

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
	live := bson.M{"status": bson.M{"$in": bson.A{
		string(StatusPending), string(StatusActive), string(StatusPastDue),
	}}}

	var ids []string
	seen := map[string]bool{}
	for _, field := range []string{"plan_id", "next_plan_id"} {
		found, err := s.distinctPlanIDs(ctx, field, live)
		if err != nil {
			return nil, err
		}
		for _, id := range found {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *Store) distinctPlanIDs(ctx context.Context, field string, filter bson.M) ([]string, error) {
	values, err := s.subscriptions.Distinct(ctx, field, filter).Raw()
	if err != nil {
		return nil, fmt.Errorf("billing: plans in use: %w", err)
	}

	elements, err := values.Values()
	if err != nil {
		return nil, fmt.Errorf("billing: plans in use: %w", err)
	}

	ids := make([]string, 0, len(elements))
	for _, value := range elements {
		if id, ok := value.StringValueOK(); ok {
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

	prices := rawPrices(raw, "prices")
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if price > 0 {
		if _, taken := prices[currency]; !taken && currency != "" {
			prices[currency] = price
		}
	}
	if currency == "" && len(prices) == 1 {
		for code := range prices {
			currency = code
		}
	}

	return Plan{
		ID:       id,
		Name:     name,
		Seats:    int(seats),
		Prices:   prices,
		Currency: currency,
		Interval: Interval(interval),
		Archived: archived,
	}
}

func rawPrices(raw bson.Raw, field string) map[string]int64 {
	prices := map[string]int64{}

	value, ok := lookup(raw, field)
	if !ok {
		return prices
	}
	nested, ok := value.DocumentOK()
	if !ok {
		return prices
	}

	elements, err := nested.Elements()
	if err != nil {
		return prices
	}
	for _, element := range elements {
		code := strings.ToUpper(strings.TrimSpace(element.Key()))
		if code == "" {
			continue
		}
		if cents, ok := numberOf(element.Value()); ok {
			prices[code] = cents
		}
	}
	return prices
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

func rawInt(raw bson.Raw, field string) (int64, bool) {
	value, ok := lookup(raw, field)
	if !ok {
		return 0, false
	}
	return numberOf(value)
}

func numberOf(value bson.RawValue) (int64, bool) {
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
