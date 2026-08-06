package organization

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID                bson.ObjectID `bson:"_id,omitempty"`
	Name              string        `bson:"name"`
	Slug              string        `bson:"slug"`
	OwnerID           bson.ObjectID `bson:"owner_id"`
	TeamSize          int           `bson:"team_size"`
	Status            string        `bson:"status"`
	Locations         []string      `bson:"locations"`
	SeatsLimit        int           `bson:"seats_limit"`
	SeatsUsed         *int          `bson:"seats_used"`
	TrafficLimitBytes int64         `bson:"traffic_limit_bytes"`
	ExpiresAt         *time.Time    `bson:"expires_at,omitempty"`
	SquadUUID         string        `bson:"squad_uuid,omitempty"`
	Dirty             bool          `bson:"dirty"`
	DirtyAt           *time.Time    `bson:"dirty_at,omitempty"`
	SyncError         string        `bson:"sync_error,omitempty"`
	SyncErrorAt       *time.Time    `bson:"sync_error_at,omitempty"`
	CreatedAt         time.Time     `bson:"created_at"`
	UpdatedAt         time.Time     `bson:"updated_at"`
}

// seatsUsed: поле может отсутствовать у организаций, созданных до интеграции.
// Указатель отличает «нет поля» от «ноль» — это нужно миграции.
func (d doc) seatsUsed() int {
	if d.SeatsUsed == nil {
		return 0
	}
	return *d.SeatsUsed
}

func (d doc) hasSeatsUsedField() bool { return d.SeatsUsed != nil }

func (d doc) toModel() *Organization {
	locations := d.Locations
	if locations == nil {
		locations = []string{}
	}

	return &Organization{
		ID:                d.ID.Hex(),
		Name:              d.Name,
		Slug:              d.Slug,
		OwnerID:           d.OwnerID.Hex(),
		TeamSize:          d.TeamSize,
		Status:            Status(d.Status),
		Locations:         locations,
		SeatsLimit:        d.SeatsLimit,
		SeatsUsed:         d.seatsUsed(),
		TrafficLimitBytes: d.TrafficLimitBytes,
		ExpiresAt:         d.ExpiresAt,
		SquadUUID:         d.SquadUUID,
		Dirty:             d.Dirty,
		DirtyAt:           d.DirtyAt,
		SyncError:         d.SyncError,
		SyncErrorAt:       d.SyncErrorAt,
		CreatedAt:         d.CreatedAt,
		UpdatedAt:         d.UpdatedAt,
	}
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
		{Keys: bson.D{{Key: "dirty", Value: 1}, {Key: "dirty_at", Value: 1}}},
		{Keys: bson.D{{Key: "status", Value: 1}}},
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

	locations := org.Locations
	if locations == nil {
		locations = []string{}
	}

	if _, err := s.col.InsertOne(ctx, doc{
		ID:                id,
		Name:              org.Name,
		Slug:              org.Slug,
		OwnerID:           ownerID,
		TeamSize:          org.TeamSize,
		Status:            string(org.Status),
		Locations:         locations,
		SeatsLimit:        org.SeatsLimit,
		SeatsUsed:         &org.SeatsUsed,
		TrafficLimitBytes: org.TrafficLimitBytes,
		ExpiresAt:         org.ExpiresAt,
		Dirty:             org.Dirty,
		DirtyAt:           org.DirtyAt,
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

// SetLocations меняет набор локаций и помечает организацию к сверке: состав
// инбаундов в скваде приводит в соответствие воркер, а не хендлер.
func (s *Store) SetLocations(ctx context.Context, id string, codes []string, now time.Time) error {
	if codes == nil {
		codes = []string{}
	}
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"locations":  codes,
		"dirty":      true,
		"dirty_at":   now,
		"updated_at": now,
	}})
}

func (s *Store) SetStatus(ctx context.Context, id string, status Status, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"status":     string(status),
		"dirty":      true,
		"dirty_at":   now,
		"updated_at": now,
	}})
}

func (s *Store) SetSquadUUID(ctx context.Context, id, squadUUID string, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{
		"squad_uuid": squadUUID,
		"updated_at": now,
	}})
}

// SetSyncError запоминает, почему сверка не смогла привести организацию
// в порядок. Текст показывается в /vpn/status и в api -doctor.
func (s *Store) SetSyncError(ctx context.Context, id, reason string, now time.Time) error {
	const maxReasonLength = 500
	if len(reason) > maxReasonLength {
		reason = reason[:maxReasonLength]
	}

	return s.update(ctx, id, bson.M{"$set": bson.M{
		"sync_error":    reason,
		"sync_error_at": now,
	}})
}

func (s *Store) ClearSyncError(ctx context.Context, id string) error {
	return s.update(ctx, id, bson.M{"$unset": bson.M{"sync_error": "", "sync_error_at": ""}})
}

func (s *Store) MarkDirty(ctx context.Context, id string, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{"dirty": true, "dirty_at": now}})
}

// ClaimDirty атомарно забирает одну организацию, ожидающую сверки. Флаг
// снимается тем же запросом, поэтому два воркера не возьмут одну запись.
func (s *Store) ClaimDirty(ctx context.Context, now time.Time) (*Organization, error) {
	var d doc
	err := s.col.FindOneAndUpdate(ctx,
		bson.M{"dirty": true, "status": bson.M{"$ne": string(StatusClosed)}},
		bson.M{"$set": bson.M{"dirty": false, "claimed_at": now}},
		options.FindOneAndUpdate().
			SetSort(bson.D{{Key: "dirty_at", Value: 1}}).
			SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "claim dirty organization")
	}
	return d.toModel(), nil
}

// ListNeedingSquad возвращает организации без сквада независимо от флага
// сверки. Это страховка от обрыва между захватом записи и завершением работы:
// ClaimDirty снимает флаг сразу, и если процесс умер следом, организация
// осталась бы без сквада навсегда — молча, потому что в очереди её больше нет.
func (s *Store) ListNeedingSquad(ctx context.Context, limit int) ([]Organization, error) {
	cur, err := s.col.Find(ctx, bson.M{
		"status": string(StatusActive),
		"$or": []bson.M{
			{"squad_uuid": bson.M{"$exists": false}},
			{"squad_uuid": ""},
		},
	}, options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("organization: list needing squad: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("organization: list needing squad: %w", err)
	}

	orgs := make([]Organization, 0, len(docs))
	for _, d := range docs {
		orgs = append(orgs, *d.toModel())
	}
	return orgs, nil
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

// TakeSeat занимает место одним запросом: условие «мест меньше лимита» и
// инкремент выполняются над одним документом атомарно. Проверка счётчиком
// с последующей вставкой пропустила бы два параллельных запроса на границе.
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

// ReleaseSeat возвращает место. Счётчик не опускается ниже нуля: повторный
// откат при ретрае не должен уводить его в минус.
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

// SetSeatsUsed используется ночным пересчётом: счётчик со временем расходится
// с реальностью из-за сбоев между занятием места и вставкой сотрудника.
func (s *Store) SetSeatsUsed(ctx context.Context, id string, used int, now time.Time) error {
	return s.update(ctx, id, bson.M{"$set": bson.M{"seats_used": used, "updated_at": now}})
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
