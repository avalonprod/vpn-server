package reconcile

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const resumeTokenID = "members_resume"

type StateStore struct {
	col *mongo.Collection
}

func NewStateStore(db *mongo.Database) *StateStore {
	return &StateStore{col: db.Collection("sync_state")}
}

func (s *StateStore) LoadResumeToken(ctx context.Context) (bson.Raw, error) {
	var doc struct {
		Token bson.Raw `bson:"token"`
	}

	err := s.col.FindOne(ctx, bson.M{"_id": resumeTokenID}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reconcile: load resume token: %w", err)
	}
	return doc.Token, nil
}

func (s *StateStore) SaveResumeToken(ctx context.Context, token bson.Raw) error {
	if len(token) == 0 {
		return nil
	}

	if _, err := s.col.UpdateOne(ctx,
		bson.M{"_id": resumeTokenID},
		bson.M{"$set": bson.M{"token": token}},
		options.UpdateOne().SetUpsert(true)); err != nil {
		return fmt.Errorf("reconcile: save resume token: %w", err)
	}
	return nil
}

func (s *StateStore) ClearResumeToken(ctx context.Context) error {
	if _, err := s.col.DeleteOne(ctx, bson.M{"_id": resumeTokenID}); err != nil {
		return fmt.Errorf("reconcile: clear resume token: %w", err)
	}
	return nil
}
