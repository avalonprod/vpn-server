package store

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/model"
)

type locationDoc struct {
	ID            bson.ObjectID `bson:"_id,omitempty"`
	Code          string        `bson:"code"`
	Name          string        `bson:"name"`
	Description   string        `bson:"description"`
	City          string        `bson:"city"`
	Country       string        `bson:"country"`
	PricePerMonth float64       `bson:"price_per_month"`
	Currency      string        `bson:"currency"`
}

func (d locationDoc) toModel() model.ServerLocation {
	return model.ServerLocation{
		ID:            d.ID.Hex(),
		Code:          d.Code,
		Name:          d.Name,
		Description:   d.Description,
		City:          d.City,
		Country:       d.Country,
		PricePerMonth: d.PricePerMonth,
		Currency:      d.Currency,
	}
}

var activeLocations = bson.M{"active": bson.M{"$ne": false}}

type LocationStore struct {
	col *mongo.Collection
}

func (s *LocationStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "code", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
	})
	return err
}

func (s *LocationStore) List(ctx context.Context) ([]model.ServerLocation, error) {
	return s.find(ctx, activeLocations,
		options.Find().SetSort(bson.D{{Key: "price_per_month", Value: 1}, {Key: "code", Value: 1}}))
}

func (s *LocationStore) ListByCodes(ctx context.Context, codes []string) ([]model.ServerLocation, error) {
	if len(codes) == 0 {
		return []model.ServerLocation{}, nil
	}

	return s.find(ctx, bson.M{
		"code":   bson.M{"$in": codes},
		"active": bson.M{"$ne": false},
	})
}

func (s *LocationStore) find(ctx context.Context, filter bson.M, opts ...options.Lister[options.FindOptions]) ([]model.ServerLocation, error) {
	cur, err := s.col.Find(ctx, filter, opts...)
	if err != nil {
		return nil, fmt.Errorf("store: list locations: %w", err)
	}

	var docs []locationDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("store: list locations: %w", err)
	}

	locations := make([]model.ServerLocation, 0, len(docs))
	for _, doc := range docs {
		locations = append(locations, doc.toModel())
	}
	return locations, nil
}
