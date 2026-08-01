package store

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/model"
)

type OrganizationStore struct {
	col *mongo.Collection
}

func (s *OrganizationStore) Create(ctx context.Context, org *model.Organization) error {
	res, err := s.col.InsertOne(ctx, org)
	if err != nil {
		return fmt.Errorf("store: create organization: %w", err)
	}
	if id, ok := res.InsertedID.(bson.ObjectID); ok {
		org.ID = id
	}
	return nil
}

func (s *OrganizationStore) GetByID(ctx context.Context, id bson.ObjectID) (*model.Organization, error) {
	var org model.Organization
	err := s.col.FindOne(ctx, bson.M{"_id": id}).Decode(&org)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get organization: %w", err)
	}
	return &org, nil
}

func (s *OrganizationStore) Update(ctx context.Context, id bson.ObjectID, set bson.M) error {
	res, err := s.col.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": set})
	if err != nil {
		return fmt.Errorf("store: update organization: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}
