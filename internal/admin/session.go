package admin

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type sessionDoc struct {
	ID         bson.ObjectID `bson:"_id,omitempty"`
	AdminID    bson.ObjectID `bson:"admin_id"`
	TokenHash  string        `bson:"token_hash"`
	UserAgent  string        `bson:"user_agent,omitempty"`
	IP         string        `bson:"ip,omitempty"`
	ExpiresAt  time.Time     `bson:"expires_at"`
	CreatedAt  time.Time     `bson:"created_at"`
	LastUsedAt time.Time     `bson:"last_used_at"`
}

func (d sessionDoc) toModel() *Session {
	return &Session{
		ID:         d.ID.Hex(),
		AdminID:    d.AdminID.Hex(),
		UserAgent:  d.UserAgent,
		IP:         d.IP,
		ExpiresAt:  d.ExpiresAt,
		CreatedAt:  d.CreatedAt,
		LastUsedAt: d.LastUsedAt,
	}
}

type SessionStore struct {
	col *mongo.Collection
}

func NewSessionStore(db *mongo.Database) *SessionStore {
	return &SessionStore{col: db.Collection("sessions")}
}

func (s *SessionStore) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "session", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "token_hash", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{Keys: bson.D{{Key: "admin_id", Value: 1}}},
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
	})
}

func (s *SessionStore) Create(ctx context.Context, session *Session, tokenHash string) error {
	adminID, err := storage.ObjectID(session.AdminID)
	if err != nil {
		return err
	}

	res, err := s.col.InsertOne(ctx, sessionDoc{
		AdminID:    adminID,
		TokenHash:  tokenHash,
		UserAgent:  session.UserAgent,
		IP:         session.IP,
		ExpiresAt:  session.ExpiresAt,
		CreatedAt:  session.CreatedAt,
		LastUsedAt: session.CreatedAt,
	})
	if err != nil {
		return fmt.Errorf("session: create: %w", err)
	}

	if id, ok := res.InsertedID.(bson.ObjectID); ok {
		session.ID = id.Hex()
	}
	return nil
}

// Rotate обменивает refresh-токен на новый одной атомарной операцией: тот, кто
// пришёл со старым токеном, либо получает обновлённую сессию, либо не получает
// ничего. Два параллельных запроса с одним токеном не создадут две сессии.
func (s *SessionStore) Rotate(ctx context.Context, oldHash, newHash string, expiresAt, now time.Time) (*Session, error) {
	if oldHash == "" {
		return nil, storage.ErrNotFound
	}

	var d sessionDoc
	err := s.col.FindOneAndUpdate(ctx,
		bson.M{"token_hash": oldHash, "expires_at": bson.M{"$gt": now}},
		bson.M{"$set": bson.M{
			"token_hash":   newHash,
			"expires_at":   expiresAt,
			"last_used_at": now,
		}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "rotate session")
	}
	return d.toModel(), nil
}

func (s *SessionStore) DeleteByToken(ctx context.Context, tokenHash string) error {
	if tokenHash == "" {
		return storage.ErrNotFound
	}

	res, err := s.col.DeleteOne(ctx, bson.M{"token_hash": tokenHash})
	if err != nil {
		return fmt.Errorf("session: delete: %w", err)
	}
	if res.DeletedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *SessionStore) DeleteByAdmin(ctx context.Context, adminID string) error {
	parsed, err := storage.ObjectID(adminID)
	if err != nil {
		return err
	}

	if _, err := s.col.DeleteMany(ctx, bson.M{"admin_id": parsed}); err != nil {
		return fmt.Errorf("session: delete by admin: %w", err)
	}
	return nil
}

func (s *SessionStore) ListByAdmin(ctx context.Context, adminID string, now time.Time) ([]Session, error) {
	parsed, err := storage.ObjectID(adminID)
	if err != nil {
		return nil, err
	}

	cur, err := s.col.Find(ctx,
		bson.M{"admin_id": parsed, "expires_at": bson.M{"$gt": now}},
		options.Find().SetSort(bson.D{{Key: "last_used_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("session: list: %w", err)
	}

	var docs []sessionDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("session: list: %w", err)
	}

	sessions := make([]Session, 0, len(docs))
	for _, d := range docs {
		sessions = append(sessions, *d.toModel())
	}
	return sessions, nil
}
