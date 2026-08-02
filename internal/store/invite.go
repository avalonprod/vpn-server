package store

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/model"
)

type inviteDoc struct {
	ID             bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	Email          string        `bson:"email"`
	Name           string        `bson:"name"`
	Permissions    []string      `bson:"permissions"`
	TokenHash      string        `bson:"token_hash"`
	InvitedBy      bson.ObjectID `bson:"invited_by"`
	ExpiresAt      time.Time     `bson:"expires_at"`
	AcceptedAt     *time.Time    `bson:"accepted_at"`
	CreatedAt      time.Time     `bson:"created_at"`
}

func (d inviteDoc) toModel() *model.Invite {
	permissions := make([]model.Permission, 0, len(d.Permissions))
	for _, p := range d.Permissions {
		permissions = append(permissions, model.Permission(p))
	}

	return &model.Invite{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Email:          d.Email,
		Name:           d.Name,
		Permissions:    permissions,
		TokenHash:      d.TokenHash,
		InvitedBy:      d.InvitedBy.Hex(),
		ExpiresAt:      d.ExpiresAt,
		AcceptedAt:     d.AcceptedAt,
		CreatedAt:      d.CreatedAt,
	}
}

type InviteStore struct {
	col *mongo.Collection
}

func (s *InviteStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "token_hash", Value: 1}},
			Options: options.Index().SetUnique(true).SetSparse(true),
		},
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
	})
	return err
}

func (s *InviteStore) Create(ctx context.Context, invite *model.Invite) error {
	id, err := objectID(invite.ID)
	if err != nil {
		return err
	}
	orgID, err := objectID(invite.OrganizationID)
	if err != nil {
		return err
	}
	invitedBy, err := objectID(invite.InvitedBy)
	if err != nil {
		return err
	}

	doc := inviteDoc{
		ID:             id,
		OrganizationID: orgID,
		Email:          invite.Email,
		Name:           invite.Name,
		Permissions:    permissionStrings(invite.Permissions),
		TokenHash:      invite.TokenHash,
		InvitedBy:      invitedBy,
		ExpiresAt:      invite.ExpiresAt,
		AcceptedAt:     invite.AcceptedAt,
		CreatedAt:      invite.CreatedAt,
	}

	if _, err := s.col.InsertOne(ctx, doc); err != nil {
		return fmt.Errorf("store: create invite: %w", err)
	}
	return nil
}

func (s *InviteStore) GetByTokenHash(ctx context.Context, hash string) (*model.Invite, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	return s.findOne(ctx, bson.M{"token_hash": hash})
}

func (s *InviteStore) GetByID(ctx context.Context, id string) (*model.Invite, error) {
	parsed, err := objectID(id)
	if err != nil {
		return nil, err
	}
	return s.findOne(ctx, bson.M{"_id": parsed})
}

func (s *InviteStore) ListByOrganization(ctx context.Context, orgID string) ([]model.Invite, error) {
	parsed, err := objectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.col.Find(ctx, bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list invites: %w", err)
	}

	var docs []inviteDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("store: list invites: %w", err)
	}

	invites := make([]model.Invite, 0, len(docs))
	for _, doc := range docs {
		invites = append(invites, *doc.toModel())
	}
	return invites, nil
}

func (s *InviteStore) MarkAccepted(ctx context.Context, id string, acceptedAt time.Time) error {
	parsed, err := objectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{
		"$set":   bson.M{"accepted_at": acceptedAt},
		"$unset": bson.M{"token_hash": ""},
	})
	if err != nil {
		return fmt.Errorf("store: update invite: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *InviteStore) Delete(ctx context.Context, id string) error {
	parsed, err := objectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.DeleteOne(ctx, bson.M{"_id": parsed})
	if err != nil {
		return fmt.Errorf("store: delete invite: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *InviteStore) findOne(ctx context.Context, filter bson.M) (*model.Invite, error) {
	var doc inviteDoc
	if err := s.col.FindOne(ctx, filter).Decode(&doc); err != nil {
		return nil, decoded(err, "get invite")
	}
	return doc.toModel(), nil
}
