package organization

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID        bson.ObjectID `bson:"_id,omitempty"`
	Name      string        `bson:"name"`
	OwnerID   bson.ObjectID `bson:"owner_id"`
	TeamSize  int           `bson:"team_size"`
	CreatedAt time.Time     `bson:"created_at"`
	UpdatedAt time.Time     `bson:"updated_at"`
}

func (d doc) toModel() *Organization {
	return &Organization{
		ID:        d.ID.Hex(),
		Name:      d.Name,
		OwnerID:   d.OwnerID.Hex(),
		TeamSize:  d.TeamSize,
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}
}

type Store struct {
	col *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{col: db.Collection("organizations")}
}

func (s *Store) Create(ctx context.Context, org *Organization) error {
	id, err := storage.ObjectID(org.ID)
	if err != nil {
		return err
	}
	ownerID, err := storage.ObjectID(org.OwnerID)
	if err != nil {
		return err
	}

	if _, err := s.col.InsertOne(ctx, doc{
		ID:        id,
		Name:      org.Name,
		OwnerID:   ownerID,
		TeamSize:  org.TeamSize,
		CreatedAt: org.CreatedAt,
		UpdatedAt: org.UpdatedAt,
	}); err != nil {
		return fmt.Errorf("organization: create: %w", err)
	}
	return nil
}

func (s *Store) UpdateName(ctx context.Context, id, name string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"name":       name,
		"updated_at": now,
	}})
	if err != nil {
		return fmt.Errorf("organization: update name: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) GetByID(ctx context.Context, id string) (*Organization, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d doc
	if err := s.col.FindOne(ctx, bson.M{"_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get organization")
	}
	return d.toModel(), nil
}
