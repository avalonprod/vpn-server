package admin

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/telegram"
	"github.com/spaceszone/vpn-server/pkg/secret"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const SessionTTL = 15 * time.Minute

type Auth struct {
	sessions *mongo.Collection
	botToken string
	admins   map[int64]bool
}

type Session struct {
	AdminID   int64     `json:"admin_id" bson:"admin_id"`
	ExpiresAt time.Time `json:"expires_at" bson:"expires_at"`
}

type AuthResponse struct {
	Session
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
}

func NewAuth(db *mongo.Database, token string, ids []int64) *Auth {
	a := &Auth{botToken: token, admins: make(map[int64]bool)}
	if db != nil {
		a.sessions = db.Collection("admin_sessions")
	}
	for _, id := range ids {
		if id > 0 {
			a.admins[id] = true
		}
	}
	return a
}

func (a *Auth) Enabled() bool {
	return a != nil && a.botToken != "" && len(a.admins) > 0 && a.sessions != nil
}

func (a *Auth) EnsureIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, a.sessions, "admin session", []mongo.IndexModel{
		{Keys: bson.D{{Key: "token_hash", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
	})
}

func (a *Auth) Exchange(ctx context.Context, raw string) (AuthResponse, error) {
	if !a.Enabled() {
		return AuthResponse{}, apperr.ErrUnauthorized
	}
	now := time.Now().UTC()
	identity, fingerprint, err := telegram.ValidateInitData(raw, a.botToken, now)
	if err != nil || !a.admins[identity.ID] {
		return AuthResponse{}, apperr.ErrUnauthorized
	}
	token, err := secret.Token()
	if err != nil {
		return AuthResponse{}, err
	}
	token = "tga_" + token
	session := Session{AdminID: identity.ID, ExpiresAt: now.Add(SessionTTL)}
	_, err = a.sessions.InsertOne(ctx, bson.M{
		"_id": fingerprint, "token_hash": secret.Hash(token), "admin_id": identity.ID,
		"expires_at": session.ExpiresAt, "created_at": now, "bot_key": secret.Hash(a.botToken),
	})
	if mongo.IsDuplicateKeyError(err) {
		return AuthResponse{}, apperr.ErrUnauthorized
	}
	if err != nil {
		return AuthResponse{}, err
	}
	return AuthResponse{Session: session, AccessToken: token, TokenType: "Bearer"}, nil
}

func (a *Auth) Authenticate(ctx context.Context, token string) (Session, error) {
	if !a.Enabled() || !strings.HasPrefix(token, "tga_") || len(token) > 128 {
		return Session{}, apperr.ErrUnauthorized
	}
	var session Session
	err := a.sessions.FindOne(ctx, bson.M{"token_hash": secret.Hash(token), "expires_at": bson.M{"$gt": time.Now().UTC()}, "bot_key": secret.Hash(a.botToken)}).Decode(&session)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Session{}, apperr.ErrUnauthorized
	}
	if err != nil {
		return Session{}, err
	}
	if !a.admins[session.AdminID] {
		return Session{}, apperr.ErrUnauthorized
	}
	return session, nil
}

func (a *Auth) Logout(ctx context.Context, token string) error {
	_, err := a.sessions.UpdateOne(ctx, bson.M{"token_hash": secret.Hash(token)}, bson.M{"$set": bson.M{"token_hash": "revoked_" + secret.Hash(token)}})
	return err
}
