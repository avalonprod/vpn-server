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

// ErrEmailExists — админ с таким email уже есть.
var ErrEmailExists = errors.New("store: email already exists")

type AdminStore struct {
	col *mongo.Collection
}

func (s *AdminStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "email", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
		{Keys: bson.D{{Key: "activation_token", Value: 1}}},
	})
	return err
}

func (s *AdminStore) Create(ctx context.Context, admin *model.Admin) error {
	res, err := s.col.InsertOne(ctx, admin)
	if isDup(err) {
		return ErrEmailExists
	}
	if err != nil {
		return fmt.Errorf("store: create admin: %w", err)
	}
	if id, ok := res.InsertedID.(bson.ObjectID); ok {
		admin.ID = id
	}
	return nil
}

func (s *AdminStore) GetByID(ctx context.Context, id bson.ObjectID) (*model.Admin, error) {
	return s.findOne(ctx, bson.M{"_id": id})
}

func (s *AdminStore) GetByEmail(ctx context.Context, email string) (*model.Admin, error) {
	return s.findOne(ctx, bson.M{"email": email})
}

func (s *AdminStore) GetByActivationToken(ctx context.Context, token string) (*model.Admin, error) {
	return s.findOne(ctx, bson.M{"activation_token": token})
}

func (s *AdminStore) ListByOrganization(ctx context.Context, orgID bson.ObjectID) ([]model.Admin, error) {
	cur, err := s.col.Find(ctx, bson.M{"organization_id": orgID},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list admins: %w", err)
	}

	admins := []model.Admin{}
	if err := cur.All(ctx, &admins); err != nil {
		return nil, fmt.Errorf("store: list admins: %w", err)
	}
	return admins, nil
}

func (s *AdminStore) Update(ctx context.Context, id bson.ObjectID, set bson.M) error {
	res, err := s.col.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": set})
	if isDup(err) {
		return ErrEmailExists
	}
	if err != nil {
		return fmt.Errorf("store: update admin: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *AdminStore) Delete(ctx context.Context, id bson.ObjectID) error {
	res, err := s.col.DeleteOne(ctx, bson.M{"_id": id})
	if err != nil {
		return fmt.Errorf("store: delete admin: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *AdminStore) findOne(ctx context.Context, filter bson.M) (*model.Admin, error) {
	var admin model.Admin
	err := s.col.FindOne(ctx, filter).Decode(&admin)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get admin: %w", err)
	}
	return &admin, nil
}
