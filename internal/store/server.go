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

type ServerStore struct {
	col *mongo.Collection
}

func (s *ServerStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
	})
	return err
}

func (s *ServerStore) Create(ctx context.Context, srv *model.Server) error {
	res, err := s.col.InsertOne(ctx, srv)
	if err != nil {
		return fmt.Errorf("store: create server: %w", err)
	}
	if id, ok := res.InsertedID.(bson.ObjectID); ok {
		srv.ID = id
	}
	return nil
}

func (s *ServerStore) GetByID(ctx context.Context, orgID, id bson.ObjectID) (*model.Server, error) {
	var srv model.Server
	err := s.col.FindOne(ctx, bson.M{"_id": id, "organization_id": orgID}).Decode(&srv)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get server: %w", err)
	}
	return &srv, nil
}

func (s *ServerStore) ListByOrganization(ctx context.Context, orgID bson.ObjectID) ([]model.Server, error) {
	cur, err := s.col.Find(ctx, bson.M{"organization_id": orgID},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list servers: %w", err)
	}

	servers := []model.Server{}
	if err := cur.All(ctx, &servers); err != nil {
		return nil, fmt.Errorf("store: list servers: %w", err)
	}
	return servers, nil
}

// CountByIDs считает, сколько из переданных серверов принадлежит организации.
func (s *ServerStore) CountByIDs(ctx context.Context, orgID bson.ObjectID, ids []bson.ObjectID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	n, err := s.col.CountDocuments(ctx, bson.M{
		"_id":             bson.M{"$in": ids},
		"organization_id": orgID,
	})
	if err != nil {
		return 0, fmt.Errorf("store: count servers: %w", err)
	}
	return n, nil
}

func (s *ServerStore) Update(ctx context.Context, orgID, id bson.ObjectID, set bson.M) error {
	res, err := s.col.UpdateOne(ctx, bson.M{"_id": id, "organization_id": orgID}, bson.M{"$set": set})
	if err != nil {
		return fmt.Errorf("store: update server: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *ServerStore) Delete(ctx context.Context, orgID, id bson.ObjectID) error {
	res, err := s.col.DeleteOne(ctx, bson.M{"_id": id, "organization_id": orgID})
	if err != nil {
		return fmt.Errorf("store: delete server: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}
