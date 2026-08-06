package activity

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID             bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	ActorID        bson.ObjectID `bson:"actor_id"`
	ActorName      string        `bson:"actor_name"`
	ActorEmail     string        `bson:"actor_email"`
	Action         string        `bson:"action"`
	Type           string        `bson:"type"`
	Target         string        `bson:"target"`
	Search         string        `bson:"search"`
	CreatedAt      time.Time     `bson:"created_at"`
}

func (d doc) toModel() Entry {
	return Entry{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Actor: Actor{
			ID:    d.ActorID.Hex(),
			Name:  d.ActorName,
			Email: d.ActorEmail,
		},
		Action:    d.Action,
		Type:      Type(d.Type),
		Target:    d.Target,
		CreatedAt: d.CreatedAt,
	}
}

type Store struct {
	col       *mongo.Collection
	retention time.Duration
}

func NewStore(db *mongo.Database, retention time.Duration) *Store {
	if retention <= 0 {
		retention = 180 * 24 * time.Hour
	}
	return &Store{col: db.Collection("activity_logs"), retention: retention}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "activity", []mongo.IndexModel{
		// _id в ключах обязателен: он же участвует в сортировке, и без него
		// Mongo не может отдать страницу по индексу и сортирует всю выборку
		// в памяти — на 200 тысячах записей это 400 мс вместо 4 мс.
		{
			Keys: bson.D{
				{Key: "organization_id", Value: 1},
				{Key: "created_at", Value: -1},
				{Key: "_id", Value: -1},
			},
		},
		{
			Keys: bson.D{
				{Key: "organization_id", Value: 1},
				{Key: "type", Value: 1},
				{Key: "created_at", Value: -1},
				{Key: "_id", Value: -1},
			},
		},
		{
			Keys:    bson.D{{Key: "created_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(int32(s.retention.Seconds())),
		},
	})
}

func (s *Store) Create(ctx context.Context, entry Entry) error {
	orgID, err := storage.ObjectID(entry.OrganizationID)
	if err != nil {
		return err
	}
	actorID, err := storage.ObjectID(entry.Actor.ID)
	if err != nil {
		return err
	}

	if _, err := s.col.InsertOne(ctx, doc{
		ID:             bson.NewObjectID(),
		OrganizationID: orgID,
		ActorID:        actorID,
		ActorName:      entry.Actor.Name,
		ActorEmail:     entry.Actor.Email,
		Action:         entry.Action,
		Type:           string(entry.Type),
		Target:         entry.Target,
		Search:         searchText(entry),
		CreatedAt:      entry.CreatedAt,
	}); err != nil {
		return fmt.Errorf("activity: create: %w", err)
	}
	return nil
}

func (s *Store) List(ctx context.Context, params ListParams) ([]Entry, int64, error) {
	orgID, err := storage.ObjectID(params.OrganizationID)
	if err != nil {
		return nil, 0, err
	}

	filter := bson.M{"organization_id": orgID}
	if params.Type != "" {
		filter["type"] = string(params.Type)
	}
	if params.Query != "" {
		// Поиск идёт по одному заранее собранному полю вместо $or по четырём:
		// то же самое совпадение по подстроке, но регулярное выражение
		// прикладывается один раз, а не четыре. Метасимволы экранируются,
		// поэтому пользовательский ввод ищется буквально.
		filter["search"] = bson.Regex{Pattern: regexp.QuoteMeta(strings.ToLower(params.Query))}
	}

	total, err := s.col.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("activity: count: %w", err)
	}

	cur, err := s.col.Find(ctx, filter,
		options.Find().
			SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
			SetSkip(int64((params.Page-1)*params.PerPage)).
			SetLimit(int64(params.PerPage)))
	if err != nil {
		return nil, 0, fmt.Errorf("activity: list: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, 0, fmt.Errorf("activity: list: %w", err)
	}

	entries := make([]Entry, 0, len(docs))
	for _, d := range docs {
		entries = append(entries, d.toModel())
	}
	return entries, total, nil
}

// searchText — то, по чему идёт поиск: все видимые поля записи одной строкой в
// нижнем регистре. Собирается при записи, чтобы не платить за это при чтении.
func searchText(entry Entry) string {
	return strings.ToLower(strings.Join([]string{
		entry.Action,
		entry.Target,
		entry.Actor.Name,
		entry.Actor.Email,
	}, " "))
}
