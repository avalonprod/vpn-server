package admin

import (
	"context"
	"sync"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/sync/singleflight"
)

type Store struct {
	db        *mongo.Database
	mu        sync.Mutex
	cached    *Overview
	flight    singleflight.Group
	serverTTL time.Duration
}

func NewStore(db *mongo.Database, serverTTL time.Duration) *Store {
	if serverTTL <= 0 {
		serverTTL = 3 * time.Minute
	}
	return &Store{db: db, serverTTL: serverTTL}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.db.Collection("users"), "admin users", []mongo.IndexModel{
		{Keys: bson.D{{Key: "organization_id", Value: 1}, {Key: "status", Value: 1}}},
	})
}

func aggregate[T any](ctx context.Context, col *mongo.Collection, pipeline mongo.Pipeline) ([]T, error) {
	cur, err := col.Aggregate(ctx, pipeline, options.Aggregate().SetAllowDiskUse(false))
	if err != nil {
		return nil, err
	}
	items := make([]T, 0)
	if err = cur.All(ctx, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func stage(key string, value any) bson.D { return bson.D{{Key: key, Value: value}} }
func eq(field string, value any) bson.M  { return bson.M{"$eq": bson.A{field, value}} }
func sumIf(condition any) bson.M         { return bson.M{"$sum": bson.M{"$cond": bson.A{condition, 1, 0}}} }
func present(field string) bson.M {
	return bson.M{"$ne": bson.A{bson.M{"$ifNull": bson.A{field, nil}}, nil}}
}

type paymentOverview struct {
	Revenue []Revenue      `bson:"revenue"`
	Counts  []PeriodCounts `bson:"counts"`
}

func (s *Store) Overview(ctx context.Context) (*Overview, error) {
	result := s.flight.DoChan("overview", func() (any, error) {
		s.mu.Lock()
		cached := s.cached
		s.mu.Unlock()
		if cached != nil && time.Since(cached.AsOf) < 30*time.Second {
			return cached, nil
		}
		queryCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		value, err := s.overview(queryCtx, time.Now().UTC())
		if err == nil {
			s.mu.Lock()
			s.cached = value
			s.mu.Unlock()
		}
		return value, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*Overview), nil
	}
}

func (s *Store) counts(ctx context.Context, collection string, filter bson.M, now time.Time, includeConnected bool) (Counts, []Day, int64, error) {
	facets := bson.M{
		"counts": mongo.Pipeline{stage("$match", filter), stage("$group", bson.M{"_id": nil, "total": bson.M{"$sum": 1}})},
		"daily": mongo.Pipeline{
			stage("$match", bson.M{"created_at": bson.M{"$gte": now.AddDate(0, 0, -30), "$lte": now}}),
			stage("$group", bson.M{"_id": bson.M{"$dateToString": bson.M{"format": "%Y-%m-%d", "date": "$created_at", "timezone": "UTC"}}, "count": bson.M{"$sum": 1}}),
			stage("$sort", bson.D{{Key: "_id", Value: 1}}),
		},
		"growth": mongo.Pipeline{
			stage("$match", bson.M{"created_at": bson.M{"$gte": now.AddDate(0, 0, -30), "$lte": now}}),
			stage("$group", bson.M{"_id": nil, "new_30_days": bson.M{"$sum": 1}, "new_7_days": sumIf(bson.M{"$gte": bson.A{"$created_at", now.AddDate(0, 0, -7)}})}),
		},
	}
	if includeConnected {
		facets["connected"] = mongo.Pipeline{
			stage("$match", bson.M{
				"status": bson.M{"$ne": "removed"},
				"$or": bson.A{
					bson.M{"first_vpn_activity_at": bson.M{"$type": "date"}},
					bson.M{"last_counter_bytes": bson.M{"$gt": int64(0)}},
				},
			}),
			stage("$count", "count"),
		}
	}
	rows, err := aggregate[struct {
		Counts    []Counts `bson:"counts"`
		Daily     []Day    `bson:"daily"`
		Growth    []Counts `bson:"growth"`
		Connected []struct {
			Count int64 `bson:"count"`
		} `bson:"connected"`
	}](ctx, s.db.Collection(collection), mongo.Pipeline{
		stage("$facet", facets),
	})
	if err != nil {
		return Counts{}, nil, 0, err
	}
	var counts Counts
	daily := []Day{}
	var connected int64
	if len(rows) > 0 {
		if len(rows[0].Counts) > 0 {
			counts = rows[0].Counts[0]
		}
		daily = rows[0].Daily
		if len(rows[0].Connected) > 0 {
			connected = rows[0].Connected[0].Count
		}
	}
	if len(rows) > 0 && len(rows[0].Growth) > 0 {
		counts.New7Days = rows[0].Growth[0].New7Days
		counts.New30Days = rows[0].Growth[0].New30Days
	}
	return counts, daily, connected, nil
}

func (s *Store) overview(ctx context.Context, now time.Time) (*Overview, error) {
	out := &Overview{AsOf: now, CacheTTLSeconds: 30, Revenue: []Revenue{}}
	var err error
	out.Organizations, out.DailyOrganizations, _, err = s.counts(ctx, "organizations", bson.M{"status": bson.M{"$ne": "closed"}}, now, false)
	if err != nil {
		return nil, err
	}
	out.Users, out.DailyUsers, out.ConnectedUsers, err = s.counts(ctx, "users", bson.M{"status": bson.M{"$ne": "removed"}}, now, true)
	if err != nil {
		return nil, err
	}
	live := bson.M{"$and": bson.A{bson.M{"$in": bson.A{"$status", bson.A{"active", "past_due"}}}, bson.M{"$gt": bson.A{"$access_until", now}}}}
	subs, err := aggregate[SubscriptionCounts](ctx, s.db.Collection("subscriptions"), mongo.Pipeline{stage("$group", bson.M{
		"_id": nil, "active_paid": sumIf(bson.M{"$and": bson.A{live, present("$current_period_end")}}),
		"trialing": sumIf(bson.M{"$and": bson.A{live, bson.M{"$not": bson.A{present("$current_period_end")}}, bson.M{"$gt": bson.A{"$trial_ends_at", now}}}}),
		"past_due": sumIf(eq("$status", "past_due")), "expired": sumIf(eq("$status", "expired")), "canceled": sumIf(eq("$status", "canceled")),
	})})
	if err != nil {
		return nil, err
	}
	if len(subs) > 0 {
		out.Subscriptions = subs[0]
	}
	paid, err := aggregate[struct {
		Count int64 `bson:"count"`
	}](ctx, s.db.Collection("invoices"), mongo.Pipeline{
		stage("$match", bson.M{"status": "paid"}), stage("$group", bson.M{"_id": "$organization_id"}), stage("$count", "count"),
	})
	if err != nil {
		return nil, err
	}
	if len(paid) > 0 {
		out.Subscriptions.PaidOrganizations = paid[0].Count
	}
	net := bson.M{"$cond": bson.A{eq("$status", "refunded"), bson.M{"$multiply": bson.A{"$amount_cents", -1}}, "$amount_cents"}}
	window := func(days int) bson.M {
		return bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$and": bson.A{bson.M{"$gte": bson.A{"$dashboard_paid_at", now.AddDate(0, 0, -days)}}, bson.M{"$lte": bson.A{"$dashboard_paid_at", now}}}}, net, 0}}}
	}
	paymentRows, err := aggregate[paymentOverview](ctx, s.db.Collection("payments"), mongo.Pipeline{
		stage("$set", bson.M{"dashboard_paid_at": bson.M{"$ifNull": bson.A{"$paid_at", "$created_at"}}}),
		stage("$facet", bson.M{
			"revenue": mongo.Pipeline{
				stage("$match", bson.M{"status": bson.M{"$in": bson.A{"succeeded", "refunded"}}}),
				stage("$group", bson.M{"_id": "$currency",
					"received_cents": bson.M{"$sum": bson.M{"$cond": bson.A{eq("$status", "succeeded"), "$amount_cents", 0}}},
					"refunded_cents": bson.M{"$sum": bson.M{"$cond": bson.A{eq("$status", "refunded"), "$amount_cents", 0}}},
					"net_cents":      bson.M{"$sum": net}, "net_7_days_cents": window(7), "net_30_days_cents": window(30),
				}),
				stage("$sort", bson.D{{Key: "_id", Value: 1}}),
			},
			"counts": mongo.Pipeline{
				stage("$match", bson.M{"status": "succeeded", "dashboard_paid_at": bson.M{"$gte": now.AddDate(0, 0, -30), "$lte": now}}),
				stage("$group", bson.M{
					"_id": nil, "last_30_days": bson.M{"$sum": 1},
					"last_7_days": sumIf(bson.M{"$gte": bson.A{"$dashboard_paid_at", now.AddDate(0, 0, -7)}}),
				}),
			},
		}),
	})
	if err != nil {
		return nil, err
	}
	if len(paymentRows) > 0 {
		out.Revenue = paymentRows[0].Revenue
		if len(paymentRows[0].Counts) > 0 {
			out.Payments = paymentRows[0].Counts[0]
		}
	}
	out.PendingNotifications, err = s.db.Collection("organizations").CountDocuments(ctx, bson.M{"lead_notice.pending": true})
	if err != nil {
		return nil, err
	}
	out.FailedNotifications, err = s.db.Collection("organizations").CountDocuments(ctx, bson.M{"lead_notice.pending": true, "lead_notice.last_error": bson.M{"$gt": ""}})
	if err != nil {
		return nil, err
	}
	planRequestPending, err := s.db.Collection("plan_requests").CountDocuments(ctx, bson.M{"telegram_notice.pending": true})
	if err != nil {
		return nil, err
	}
	planRequestFailed, err := s.db.Collection("plan_requests").CountDocuments(ctx, bson.M{"telegram_notice.pending": true, "telegram_notice.last_error": bson.M{"$gt": ""}})
	if err != nil {
		return nil, err
	}
	out.PendingNotifications += planRequestPending
	out.FailedNotifications += planRequestFailed
	return out, nil
}

func pageFilter(cursor string, limit int) (bson.M, error) {
	if limit < 1 || limit > 100 {
		return nil, apperr.Invalid("limit must be between 1 and 100")
	}
	filter := bson.M{}
	if cursor != "" {
		id, err := bson.ObjectIDFromHex(cursor)
		if err != nil {
			return nil, apperr.Invalid("invalid cursor")
		}
		filter["_id"] = bson.M{"$lt": id}
	}
	return filter, nil
}

func (s *Store) Organizations(ctx context.Context, cursor string, limit int) (OrganizationPage, error) {
	filter, err := pageFilter(cursor, limit)
	if err != nil {
		return OrganizationPage{}, err
	}
	items, err := s.organizations(ctx, filter, limit+1)
	if err != nil {
		return OrganizationPage{}, err
	}
	page := OrganizationPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = page.Items[limit-1].ID
	}
	return page, nil
}

func (s *Store) Organization(ctx context.Context, id string) (*Organization, error) {
	parsed, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return nil, apperr.ErrNotFound
	}
	items, err := s.organizations(ctx, bson.M{"_id": parsed}, 1)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, apperr.ErrNotFound
	}
	return &items[0], nil
}

func (s *Store) organizations(ctx context.Context, filter bson.M, limit int) ([]Organization, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	items, err := aggregate[Organization](ctx, s.db.Collection("organizations"), mongo.Pipeline{
		stage("$match", filter), stage("$sort", bson.D{{Key: "_id", Value: -1}}), stage("$limit", limit),
		stage("$lookup", bson.M{"from": "users", "localField": "owner_id", "foreignField": "_id", "as": "owners", "pipeline": mongo.Pipeline{stage("$project", bson.M{
			"_id": 0, "id": bson.M{"$toString": "$_id"}, "name": 1, "email": 1, "contact": 1, "status": 1, "email_verified": 1,
			"provisioned":           bson.M{"$ne": bson.A{bson.M{"$ifNull": bson.A{"$rw_short_uuid", ""}}, ""}},
			"traffic_observed":      bson.M{"$or": bson.A{present("$first_vpn_activity_at"), bson.M{"$gt": bson.A{"$last_counter_bytes", 0}}}},
			"first_vpn_activity_at": 1, "last_vpn_activity_at": 1, "last_sampled_at": 1, "vpn_observed_at": 1,
		})}}),
		stage("$lookup", bson.M{"from": "users", "localField": "_id", "foreignField": "organization_id", "as": "members", "pipeline": mongo.Pipeline{
			stage("$match", bson.M{"status": bson.M{"$ne": "removed"}}), stage("$count", "count"),
		}}),
		stage("$lookup", bson.M{"from": "subscriptions", "localField": "_id", "foreignField": "organization_id", "as": "subscriptions", "pipeline": mongo.Pipeline{
			stage("$lookup", bson.M{"from": "plans", "localField": "plan_id", "foreignField": "_id", "as": "plans", "pipeline": mongo.Pipeline{stage("$project", bson.M{"name": 1})}}),
			stage("$project", bson.M{"_id": 0, "plan_id": 1, "plan_name": bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$plans.name", 0}}, ""}}, "status": 1, "trial_ends_at": 1, "current_period_end": 1, "access_until": 1}),
		}}),
		stage("$project", bson.M{
			"_id": 0, "id": bson.M{"$toString": "$_id"}, "name": 1, "status": 1, "created_at": 1, "team_size": 1, "seats_limit": 1, "utm": 1,
			"users_count": bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$members.count", 0}}, 0}},
			"owner":       bson.M{"$arrayElemAt": bson.A{"$owners", 0}}, "subscription": bson.M{"$arrayElemAt": bson.A{"$subscriptions", 0}},
			"access_active": bson.M{"$and": bson.A{eq("$status", "active"), bson.M{"$or": bson.A{bson.M{"$not": bson.A{present("$expires_at")}}, bson.M{"$gt": bson.A{"$expires_at", now}}}}}},
		}),
	})
	for i := range items {
		if o := items[i].Owner; o != nil {
			o.VPNConnectionStatus = "unknown"
			if o.VPNObservedAt != nil {
				o.VPNConnectionStatus = "no_traffic_observed"
			}
			if o.TrafficObserved {
				o.VPNConnectionStatus = "traffic_observed"
			}
		}
	}
	return items, err
}

func (s *Store) Servers(ctx context.Context, cursor string, limit int) (ServerPage, error) {
	filter, err := pageFilter(cursor, limit)
	if err != nil {
		return ServerPage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	items, err := aggregate[Server](ctx, s.db.Collection("servers"), mongo.Pipeline{
		stage("$match", filter), stage("$sort", bson.D{{Key: "_id", Value: -1}}), stage("$limit", limit+1),
		stage("$project", bson.M{"_id": 0, "id": bson.M{"$toString": "$_id"}, "code": 1, "name": 1, "admin_status": 1, "health": 1, "health_checked_at": 1}),
	})
	if err != nil {
		return ServerPage{}, err
	}
	now := time.Now().UTC()
	page := ServerPage{AsOf: now, Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = page.Items[limit-1].ID
	}
	for i := range page.Items {
		v := &page.Items[i]
		v.Stale = v.CheckedAt == nil || now.Sub(*v.CheckedAt) > s.serverTTL
		v.Status = "unknown"
		if !v.Stale {
			switch v.Health {
			case "up":
				v.Status = "available"
			case "down":
				v.Status = "unavailable"
			case "degraded":
				v.Status = "degraded"
			}
		}
		switch v.AdminStatus {
		case "maintenance":
			v.Status = "maintenance"
		case "standby", "retired":
			v.Status = "unavailable"
		}
	}
	return page, nil
}
