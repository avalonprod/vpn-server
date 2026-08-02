package store

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/model"
)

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

// activeFilter отбирает локации, которые не выключены явно.
// Документы без поля active считаются активными — каталог заполняется
// вручную, и требовать это поле было бы лишним.
var activeFilter = bson.M{"active": bson.M{"$ne": false}}

// List возвращает локации каталога.
func (s *LocationStore) List(ctx context.Context) ([]model.ServerLocation, error) {
	cur, err := s.col.Find(ctx, activeFilter,
		options.Find().SetSort(bson.D{{Key: "price_per_month", Value: 1}, {Key: "code", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list locations: %w", err)
	}

	locations := []model.ServerLocation{}
	if err := cur.All(ctx, &locations); err != nil {
		return nil, fmt.Errorf("store: list locations: %w", err)
	}
	return locations, nil
}

// ListByCodes возвращает локации по кодам, кроме выключенных.
func (s *LocationStore) ListByCodes(ctx context.Context, codes []string) ([]model.ServerLocation, error) {
	if len(codes) == 0 {
		return []model.ServerLocation{}, nil
	}

	cur, err := s.col.Find(ctx, bson.M{
		"code":   bson.M{"$in": codes},
		"active": bson.M{"$ne": false},
	})
	if err != nil {
		return nil, fmt.Errorf("store: list locations by codes: %w", err)
	}

	locations := []model.ServerLocation{}
	if err := cur.All(ctx, &locations); err != nil {
		return nil, fmt.Errorf("store: list locations by codes: %w", err)
	}
	return locations, nil
}

// GetByCode ищет локацию по коду независимо от активности.
func (s *LocationStore) GetByCode(ctx context.Context, code string) (*model.ServerLocation, error) {
	var location model.ServerLocation
	err := s.col.FindOne(ctx, bson.M{"code": code}).Decode(&location)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get location: %w", err)
	}
	return &location, nil
}
