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

// StateStore хранит resume token потока изменений. Без него после перезапуска
// воркер продолжил бы слушать с текущего момента и пропустил всё, что
// случилось, пока он лежал.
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
