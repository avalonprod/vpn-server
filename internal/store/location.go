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

// List возвращает активные локации каталога.
func (s *LocationStore) List(ctx context.Context) ([]model.ServerLocation, error) {
	cur, err := s.col.Find(ctx, bson.M{"active": true},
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

// ListByCodes возвращает активные локации по кодам.
func (s *LocationStore) ListByCodes(ctx context.Context, codes []string) ([]model.ServerLocation, error) {
	if len(codes) == 0 {
		return []model.ServerLocation{}, nil
	}

	cur, err := s.col.Find(ctx, bson.M{"code": bson.M{"$in": codes}, "active": true})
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

// Count считает все локации в каталоге.
func (s *LocationStore) Count(ctx context.Context) (int64, error) {
	n, err := s.col.CountDocuments(ctx, bson.M{})
	if err != nil {
		return 0, fmt.Errorf("store: count locations: %w", err)
	}
	return n, nil
}

// CreateMany добавляет локации. Дубликаты по code пропускаются —
// это делает наполнение каталога безопасным при параллельном старте.
func (s *LocationStore) CreateMany(ctx context.Context, locations []model.ServerLocation) (int, error) {
	if len(locations) == 0 {
		return 0, nil
	}

	docs := make([]any, 0, len(locations))
	for i := range locations {
		docs = append(docs, locations[i])
	}

	res, err := s.col.InsertMany(ctx, docs, options.InsertMany().SetOrdered(false))
	inserted := 0
	if res != nil {
		inserted = len(res.InsertedIDs)
	}
	if err != nil && !isDup(err) {
		return inserted, fmt.Errorf("store: create locations: %w", err)
	}
	return inserted, nil
}
