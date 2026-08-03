package store

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

var (
	ErrNotFound    = errors.New("store: not found")
	ErrInvalidID   = errors.New("store: invalid id")
	ErrEmailExists = errors.New("store: email already exists")
)

type Store struct {
	Organizations *OrganizationStore
	Admins        *AdminStore
	Locations     *LocationStore
}

func New(db *mongo.Database) *Store {
	return &Store{
		Organizations: &OrganizationStore{col: db.Collection("organizations")},
		Admins:        &AdminStore{col: db.Collection("admins")},
		Locations:     &LocationStore{col: db.Collection("locations")},
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	type indexer interface {
		ensureIndexes(context.Context) error
	}

	for _, st := range []indexer{s.Admins, s.Locations} {
		if err := st.ensureIndexes(ctx); err != nil {
			return fmt.Errorf("store: ensure indexes: %w", err)
		}
	}
	return nil
}

func NewID() string {
	return bson.NewObjectID().Hex()
}

func objectID(id string) (bson.ObjectID, error) {
	parsed, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return bson.NilObjectID, ErrInvalidID
	}
	return parsed, nil
}

func isDup(err error) bool {
	return mongo.IsDuplicateKeyError(err)
}

func decoded(err error, what string) error {
	if errors.Is(err, mongo.ErrNoDocuments) {
		return ErrNotFound
	}
	return fmt.Errorf("store: %s: %w", what, err)
}
