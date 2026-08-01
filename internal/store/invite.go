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

type InviteStore struct {
	col *mongo.Collection
}

func (s *InviteStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "token", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
	})
	return err
}

func (s *InviteStore) Create(ctx context.Context, invite *model.Invite) error {
	res, err := s.col.InsertOne(ctx, invite)
	if err != nil {
		return fmt.Errorf("store: create invite: %w", err)
	}
	if id, ok := res.InsertedID.(bson.ObjectID); ok {
		invite.ID = id
	}
	return nil
}

func (s *InviteStore) GetByToken(ctx context.Context, token string) (*model.Invite, error) {
	return s.findOne(ctx, bson.M{"token": token})
}

func (s *InviteStore) GetByID(ctx context.Context, id bson.ObjectID) (*model.Invite, error) {
	return s.findOne(ctx, bson.M{"_id": id})
}

func (s *InviteStore) ListByOrganization(ctx context.Context, orgID bson.ObjectID) ([]model.Invite, error) {
	cur, err := s.col.Find(ctx, bson.M{"organization_id": orgID},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list invites: %w", err)
	}

	invites := []model.Invite{}
	if err := cur.All(ctx, &invites); err != nil {
		return nil, fmt.Errorf("store: list invites: %w", err)
	}
	return invites, nil
}

func (s *InviteStore) Update(ctx context.Context, id bson.ObjectID, set bson.M) error {
	res, err := s.col.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": set})
	if err != nil {
		return fmt.Errorf("store: update invite: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *InviteStore) Delete(ctx context.Context, id bson.ObjectID) error {
	res, err := s.col.DeleteOne(ctx, bson.M{"_id": id})
	if err != nil {
		return fmt.Errorf("store: delete invite: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *InviteStore) findOne(ctx context.Context, filter bson.M) (*model.Invite, error) {
	var invite model.Invite
	err := s.col.FindOne(ctx, filter).Decode(&invite)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get invite: %w", err)
	}
	return &invite, nil
}
