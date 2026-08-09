package activity

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID             bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	ActorID        bson.ObjectID `bson:"actor_id"`
	ActorName      string        `bson:"actor_name"`
	ActorEmail     string        `bson:"actor_email"`
	Action         string        `bson:"action"`
	Type           string        `bson:"type"`
	Target         string        `bson:"target"`
	CreatedAt      time.Time     `bson:"created_at"`
}

type Store struct {
	col       *mongo.Collection
	retention time.Duration
}

func NewStore(db *mongo.Database, retention time.Duration) *Store {
	if retention <= 0 {
		retention = 180 * 24 * time.Hour
	}
	return &Store{col: db.Collection("activity_logs"), retention: retention}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "activity", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "created_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(int32(s.retention.Seconds())),
		},
	})
}

func (s *Store) Create(ctx context.Context, entry Entry) error {
	orgID, err := storage.ObjectID(entry.OrganizationID)
	if err != nil {
		return err
	}
	actorID, err := storage.ObjectID(entry.Actor.ID)
	if err != nil {
		return err
	}

	if _, err := s.col.InsertOne(ctx, doc{
		ID:             bson.NewObjectID(),
		OrganizationID: orgID,
		ActorID:        actorID,
		ActorName:      entry.Actor.Name,
		ActorEmail:     entry.Actor.Email,
		Action:         entry.Action,
		Type:           string(entry.Type),
		Target:         entry.Target,
		CreatedAt:      entry.CreatedAt,
	}); err != nil {
		return fmt.Errorf("activity: create: %w", err)
	}
	return nil
}
