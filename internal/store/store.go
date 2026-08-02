// Package store — работа с MongoDB.
package store

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

// ErrNotFound — документ не найден.
var ErrNotFound = errors.New("store: not found")

// Store собирает все коллекции приложения.
type Store struct {
	Organizations *OrganizationStore
	Admins        *AdminStore
	Invites       *InviteStore
	Users         *UserStore
	Servers       *ServerStore
	Locations     *LocationStore
}

// New создаёт хранилища поверх базы.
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

// EnsureIndexes создаёт необходимые индексы.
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

// isDup сообщает, что нарушен уникальный индекс.
func isDup(err error) bool {
	return mongo.IsDuplicateKeyError(err)
}
