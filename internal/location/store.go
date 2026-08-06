package location

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID            bson.ObjectID `bson:"_id,omitempty"`
	Code          string        `bson:"code"`
	Name          string        `bson:"name"`
	Description   string        `bson:"description"`
	City          string        `bson:"city"`
	Country       string        `bson:"country"`
	PricePerMonth float64       `bson:"price_per_month"`
	Currency      string        `bson:"currency"`
	InboundTags   []string      `bson:"inbound_tags"`
	Active        bool          `bson:"active"`
}

func (d doc) toModel() Location {
	return Location{
		ID:            d.ID.Hex(),
		Code:          d.Code,
		Name:          d.Name,
		Description:   d.Description,
		City:          d.City,
		Country:       d.Country,
		PricePerMonth: d.PricePerMonth,
		Currency:      d.Currency,
		InboundTags:   d.InboundTags,
	}
}

type Store struct {
	col *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{col: db.Collection("locations")}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "location", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "code", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
	})
}

// ListByCodes возвращает включённые локации по кодам. Используется сверкой,
// чтобы собрать теги инбаундов для сквада организации.
func (s *Store) ListByCodes(ctx context.Context, codes []string) ([]Location, error) {
	if len(codes) == 0 {
		return []Location{}, nil
	}

	cur, err := s.col.Find(ctx, bson.M{
		"code":   bson.M{"$in": codes},
		"active": bson.M{"$ne": false},
	})
	if err != nil {
		return nil, fmt.Errorf("location: list by codes: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("location: list by codes: %w", err)
	}

	locations := make([]Location, 0, len(docs))
	for _, d := range docs {
		locations = append(locations, d.toModel())
	}
	return locations, nil
}

func (s *Store) List(ctx context.Context) ([]Location, error) {
	cur, err := s.col.Find(ctx,
		bson.M{"active": bson.M{"$ne": false}},
		options.Find().SetSort(bson.D{{Key: "price_per_month", Value: 1}, {Key: "code", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("location: list: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("location: list: %w", err)
	}

	locations := make([]Location, 0, len(docs))
	for _, d := range docs {
		locations = append(locations, d.toModel())
	}
	return locations, nil
}
