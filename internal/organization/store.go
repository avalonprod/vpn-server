package organization

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	LeadNotice        *leadNoticeDoc `bson:"lead_notice,omitempty"`
	ID                bson.ObjectID  `bson:"_id,omitempty"`
	Name              string         `bson:"name"`
	Slug              string         `bson:"slug"`
	OwnerID           bson.ObjectID  `bson:"owner_id"`
	TeamSize          int            `bson:"team_size"`
	Status            string         `bson:"status"`
	SeatsLimit        int            `bson:"seats_limit"`
	SeatsUsed         int            `bson:"seats_used"`
	TrafficLimitBytes int64          `bson:"traffic_limit_bytes"`
	ExpiresAt         *time.Time     `bson:"expires_at,omitempty"`
	UTM               *utmDoc        `bson:"utm,omitempty"`
	Branding          bson.RawValue  `bson:"branding,omitempty"`
	CreatedAt         time.Time      `bson:"created_at"`
	UpdatedAt         time.Time      `bson:"updated_at"`
}

type utmDoc struct {
	Source   string `bson:"source,omitempty"`
	Medium   string `bson:"medium,omitempty"`
	Campaign string `bson:"campaign,omitempty"`
	Term     string `bson:"term,omitempty"`
	Content  string `bson:"content,omitempty"`
}

func utmDocOf(u *UTM) *utmDoc {
	if u == nil {
		return nil
	}
	return &utmDoc{
		Source:   u.Source,
		Medium:   u.Medium,
		Campaign: u.Campaign,
		Term:     u.Term,
		Content:  u.Content,
	}
}

func (d *utmDoc) toModel() *UTM {
	if d == nil {
		return nil
	}
	return &UTM{
		Source:   d.Source,
		Medium:   d.Medium,
		Campaign: d.Campaign,
		Term:     d.Term,
		Content:  d.Content,
	}
}

func (d doc) toModel() *Organization {
	brand := brandingFrom(d.Branding)
	if problems := brand.Problems(); len(problems) > 0 {
		slog.Warn("invalid organization branding, using defaults", "organization_id", d.ID.Hex(), "problems", problems)
	}
	return &Organization{
		ID:                d.ID.Hex(),
		Name:              d.Name,
		Slug:              d.Slug,
		OwnerID:           d.OwnerID.Hex(),
		TeamSize:          d.TeamSize,
		Status:            Status(d.Status),
		SeatsLimit:        d.SeatsLimit,
		SeatsUsed:         d.SeatsUsed,
		TrafficLimitBytes: d.TrafficLimitBytes,
		ExpiresAt:         d.ExpiresAt,
		UTM:               d.UTM.toModel(),
		Branding:          brand,
		CreatedAt:         d.CreatedAt,
		UpdatedAt:         d.UpdatedAt,
	}
}

type entitlement struct {
	Enabled      bool  `bson:"enabled"`
	TrafficLimit int64 `bson:"traffic_limit_bytes"`
}

type Store struct {
	col *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{col: db.Collection("organizations")}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "organization", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "slug", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys: bson.D{{Key: "branding.domain", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"branding.domain": bson.M{"$type": "string"}}).
				SetCollation(brandingDomainCollation()),
		},
	})
}

func (s *Store) Create(ctx context.Context, org *Organization) error {
	id, err := storage.ObjectID(org.ID)
	if err != nil {
		return err
	}
	ownerID, err := storage.ObjectID(org.OwnerID)
	if err != nil {
		return err
	}
	brand, err := brandingRawOf(org.Branding)
	if err != nil {
		return fmt.Errorf("organization: create branding: %w", err)
	}

	if _, err := s.col.InsertOne(ctx, doc{
		ID:                id,
		Name:              org.Name,
		Slug:              org.Slug,
		OwnerID:           ownerID,
		TeamSize:          org.TeamSize,
		Status:            string(org.Status),
		SeatsLimit:        org.SeatsLimit,
		SeatsUsed:         org.SeatsUsed,
		TrafficLimitBytes: org.TrafficLimitBytes,
		ExpiresAt:         org.ExpiresAt,
		UTM:               utmDocOf(org.UTM),
		Branding:          brand,
		LeadNotice:        newLeadNotice(org.LeadRecipients, org.CreatedAt),
		CreatedAt:         org.CreatedAt,
		UpdatedAt:         org.UpdatedAt,
	}); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("organization: create: %w", err)
	}
	return nil
}

func (s *Store) UpdateName(ctx context.Context, id, name string, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"name":       name,
		"updated_at": now,
	}})
}

func (s *Store) SetStatus(ctx context.Context, id string, status Status, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"status":     string(status),
		"updated_at": now,
	}})
}

func (s *Store) GetByID(ctx context.Context, id string) (*Organization, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}
	return s.findOne(ctx, bson.M{"_id": parsed})
}

func (s *Store) GetBySlug(ctx context.Context, slug string) (*Organization, error) {
	return s.findOne(ctx, bson.M{"slug": slug})
}

func (s *Store) TakeSeat(ctx context.Context, id string, now time.Time) (*Organization, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d doc
	err = s.col.FindOneAndUpdate(ctx,
		bson.M{
			"_id":    parsed,
			"status": string(StatusActive),
			"$expr":  bson.M{"$lt": bson.A{"$seats_used", "$seats_limit"}},
		},
		bson.M{"$inc": bson.M{"seats_used": 1}, "$set": bson.M{"updated_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "take seat")
	}
	return d.toModel(), nil
}

func (s *Store) TakeSeats(ctx context.Context, id string, count int, now time.Time) (*Organization, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}
	if count < 1 {
		return nil, storage.ErrNotFound
	}

	var d doc
	err = s.col.FindOneAndUpdate(ctx,
		bson.M{
			"_id":    parsed,
			"status": string(StatusActive),
			"$expr":  bson.M{"$lte": bson.A{bson.M{"$add": bson.A{"$seats_used", count}}, "$seats_limit"}},
		},
		bson.M{"$inc": bson.M{"seats_used": count}, "$set": bson.M{"updated_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "take seats")
	}
	return d.toModel(), nil
}

func (s *Store) ReleaseSeats(ctx context.Context, id string, count int, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}
	if count < 1 {
		return nil
	}

	if _, err := s.col.UpdateOne(ctx,
		bson.M{"_id": parsed, "seats_used": bson.M{"$gte": count}},
		bson.M{"$inc": bson.M{"seats_used": -count}, "$set": bson.M{"updated_at": now}}); err != nil {
		return fmt.Errorf("organization: release seats: %w", err)
	}
	return nil
}

func (s *Store) ReleaseSeat(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.col.UpdateOne(ctx,
		bson.M{"_id": parsed, "seats_used": bson.M{"$gt": 0}},
		bson.M{"$inc": bson.M{"seats_used": -1}, "$set": bson.M{"updated_at": now}}); err != nil {
		return fmt.Errorf("organization: release seat: %w", err)
	}
	return nil
}

func (s *Store) SetSeatsLimit(ctx context.Context, id string, limit int, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"seats_limit": limit,
		"updated_at":  now,
	}})
}

func (s *Store) SetEntitlement(ctx context.Context, id string, seatsLimit int,
	expiresAt, now time.Time) error {

	return s.update(ctx, id, bson.M{"$set": bson.M{
		"seats_limit": seatsLimit,
		"expires_at":  expiresAt,
		"updated_at":  now,
	}})
}

func (s *Store) SetSeatsUsed(ctx context.Context, id string, used int, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{"seats_used": used, "updated_at": now}})
}

func (s *Store) FixSeatsUsed(ctx context.Context, id string, was, used int, now time.Time) (bool, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return false, err
	}

	res, err := s.col.UpdateOne(ctx,
		bson.M{"_id": parsed, "seats_used": was},
		bson.M{"$set": bson.M{"seats_used": used, "updated_at": now}})
	if err != nil {
		return false, fmt.Errorf("organization: fix seats used: %w", err)
	}
	return res.ModifiedCount > 0, nil
}

func (s *Store) ListEntitlementDrift(ctx context.Context, limit int) ([]Organization, error) {
	cur, err := s.col.Find(ctx, bson.M{"$expr": bson.M{"$or": entitlementDiff()}},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("organization: list entitlement drift: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("organization: list entitlement drift: %w", err)
	}

	orgs := make([]Organization, 0, len(docs))
	for _, d := range docs {
		orgs = append(orgs, *d.toModel())
	}
	return orgs, nil
}

func activeNow() bson.M {
	return bson.M{"$and": bson.A{
		bson.M{"$eq": bson.A{defaulted("$status", ""), string(StatusActive)}},
		bson.M{"$or": bson.A{
			bson.M{"$eq": bson.A{defaulted("$expires_at", nil), nil}},
			bson.M{"$gt": bson.A{"$expires_at", "$$NOW"}},
		}},
	}}
}

func entitlementDiff() bson.A {
	return bson.A{
		bson.M{"$ne": bson.A{activeNow(), defaulted("$synced_entitlement.enabled", nil)}},
		bson.M{"$ne": bson.A{
			defaulted("$traffic_limit_bytes", int64(0)),
			defaulted("$synced_entitlement.traffic_limit_bytes", int64(0)),
		}},
	}
}

func entitlementMatches(ent Entitlement) bson.A {
	return bson.A{
		bson.M{"$eq": bson.A{activeNow(), ent.Enabled}},
		bson.M{"$eq": bson.A{defaulted("$traffic_limit_bytes", int64(0)), ent.TrafficLimit}},
	}
}

func defaulted(path string, zero any) bson.M {
	return bson.M{"$ifNull": bson.A{path, zero}}
}

func (s *Store) EntitlementSynced(ctx context.Context, id string) (bool, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return false, err
	}

	count, err := s.col.CountDocuments(ctx,
		bson.M{"_id": parsed, "$expr": bson.M{"$or": entitlementDiff()}})
	if err != nil {
		return false, fmt.Errorf("organization: entitlement synced: %w", err)
	}
	return count == 0, nil
}

func (s *Store) MarkEntitlementSynced(ctx context.Context, id string, ent Entitlement) (bool, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return false, err
	}

	res, err := s.col.UpdateOne(ctx,
		bson.M{"_id": parsed, "$expr": bson.M{"$and": entitlementMatches(ent)}},
		bson.M{"$set": bson.M{"synced_entitlement": entitlement{
			Enabled:      ent.Enabled,
			TrafficLimit: ent.TrafficLimit,
		}}})
	if err != nil {
		return false, fmt.Errorf("organization: mark entitlement synced: %w", err)
	}
	return res.MatchedCount > 0, nil
}

func (s *Store) ListActive(ctx context.Context) ([]Organization, error) {
	cur, err := s.col.Find(ctx, bson.M{"status": bson.M{"$ne": string(StatusClosed)}})
	if err != nil {
		return nil, fmt.Errorf("organization: list: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("organization: list: %w", err)
	}

	orgs := make([]Organization, 0, len(docs))
	for _, d := range docs {
		orgs = append(orgs, *d.toModel())
	}
	return orgs, nil
}

func (s *Store) update(ctx context.Context, id string, change bson.M) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.UpdateOne(ctx, bson.M{"_id": parsed}, change)
	if err != nil {
		return fmt.Errorf("organization: update: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) findOne(ctx context.Context, filter bson.M) (*Organization, error) {
	var d doc
	if err := s.col.FindOne(ctx, filter).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get organization")
	}
	return d.toModel(), nil
}
