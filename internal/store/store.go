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
	Invites       *InviteStore
	Users         *UserStore
	Servers       *ServerStore
	Locations     *LocationStore
}

func New(db *mongo.Database) *Store {
	return &Store{
		Organizations: &OrganizationStore{col: db.Collection("organizations")},
		Admins:        &AdminStore{col: db.Collection("admins")},
		Invites:       &InviteStore{col: db.Collection("invites")},
		Users:         &UserStore{col: db.Collection("users")},
		Servers:       &ServerStore{col: db.Collection("servers")},
		Locations:     &LocationStore{col: db.Collection("locations")},
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	type indexer interface {
		ensureIndexes(context.Context) error
	}

	for _, st := range []indexer{s.Admins, s.Invites, s.Users, s.Servers, s.Locations} {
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

func objectIDs(ids []string) ([]bson.ObjectID, error) {
	out := make([]bson.ObjectID, 0, len(ids))
	for _, id := range ids {
		parsed, err := objectID(id)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}

func hexIDs(ids []bson.ObjectID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.Hex())
	}
	return out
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
