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

type adminDoc struct {
	ID                  bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID      bson.ObjectID `bson:"organization_id"`
	Name                string        `bson:"name"`
	Email               string        `bson:"email"`
	PasswordHash        string        `bson:"password_hash"`
	Role                string        `bson:"role"`
	Permissions         []string      `bson:"permissions"`
	AcceptedTerms       bool          `bson:"accepted_terms"`
	EmailVerified       bool          `bson:"email_verified"`
	ActivationTokenHash string        `bson:"activation_token_hash"`
	ActivationExpiresAt time.Time     `bson:"activation_expires_at"`
	ActivationSentAt    time.Time     `bson:"activation_sent_at"`
	ActivatedAt         *time.Time    `bson:"activated_at"`
	CreatedAt           time.Time     `bson:"created_at"`
	UpdatedAt           time.Time     `bson:"updated_at"`
}

func (d adminDoc) toModel() *model.Admin {
	permissions := make([]model.Permission, 0, len(d.Permissions))
	for _, p := range d.Permissions {
		permissions = append(permissions, model.Permission(p))
	}

	return &model.Admin{
		ID:                  d.ID.Hex(),
		OrganizationID:      d.OrganizationID.Hex(),
		Name:                d.Name,
		Email:               d.Email,
		PasswordHash:        d.PasswordHash,
		Role:                model.Role(d.Role),
		Permissions:         permissions,
		AcceptedTerms:       d.AcceptedTerms,
		EmailVerified:       d.EmailVerified,
		ActivationTokenHash: d.ActivationTokenHash,
		ActivationExpiresAt: d.ActivationExpiresAt,
		ActivationSentAt:    d.ActivationSentAt,
		ActivatedAt:         d.ActivatedAt,
		CreatedAt:           d.CreatedAt,
		UpdatedAt:           d.UpdatedAt,
	}
}

func permissionStrings(permissions []model.Permission) []string {
	out := make([]string, 0, len(permissions))
	for _, p := range permissions {
		out = append(out, string(p))
	}
	return out
}

type AdminStore struct {
	col *mongo.Collection
}

func (s *AdminStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "email", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
		{Keys: bson.D{{Key: "activation_token_hash", Value: 1}}},
	})
	return err
}

func (s *AdminStore) Create(ctx context.Context, admin *model.Admin) error {
	id, err := objectID(admin.ID)
	if err != nil {
		return err
	}
	orgID, err := objectID(admin.OrganizationID)
	if err != nil {
		return err
	}

	doc := adminDoc{
		ID:                  id,
		OrganizationID:      orgID,
		Name:                admin.Name,
		Email:               admin.Email,
		PasswordHash:        admin.PasswordHash,
		Role:                string(admin.Role),
		Permissions:         permissionStrings(admin.Permissions),
		AcceptedTerms:       admin.AcceptedTerms,
		EmailVerified:       admin.EmailVerified,
		ActivationTokenHash: admin.ActivationTokenHash,
		ActivationExpiresAt: admin.ActivationExpiresAt,
		ActivationSentAt:    admin.ActivationSentAt,
		ActivatedAt:         admin.ActivatedAt,
		CreatedAt:           admin.CreatedAt,
		UpdatedAt:           admin.UpdatedAt,
	}

	if _, err := s.col.InsertOne(ctx, doc); err != nil {
		if isDup(err) {
			return ErrEmailExists
		}
		return fmt.Errorf("store: create admin: %w", err)
	}
	return nil
}

func (s *AdminStore) GetByID(ctx context.Context, id string) (*model.Admin, error) {
	parsed, err := objectID(id)
	if err != nil {
		return nil, err
	}
	return s.findOne(ctx, bson.M{"_id": parsed})
}

func (s *AdminStore) GetByEmail(ctx context.Context, email string) (*model.Admin, error) {
	return s.findOne(ctx, bson.M{"email": email})
}

func (s *AdminStore) GetByActivationTokenHash(ctx context.Context, hash string) (*model.Admin, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	return s.findOne(ctx, bson.M{"activation_token_hash": hash})
}

func (s *AdminStore) ListByOrganization(ctx context.Context, orgID string) ([]model.Admin, error) {
	parsed, err := objectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.col.Find(ctx, bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list admins: %w", err)
	}

	var docs []adminDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("store: list admins: %w", err)
	}

	admins := make([]model.Admin, 0, len(docs))
	for _, doc := range docs {
		admins = append(admins, *doc.toModel())
	}
	return admins, nil
}

func (s *AdminStore) UpdatePermissions(ctx context.Context, id string, permissions []model.Permission, now time.Time) error {
	return s.update(ctx, id, bson.M{
		"permissions": permissionStrings(permissions),
		"updated_at":  now,
	})
}

func (s *AdminStore) MarkEmailVerified(ctx context.Context, id string, now time.Time) error {
	return s.update(ctx, id, bson.M{
		"email_verified":        true,
		"activated_at":          now,
		"activation_token_hash": "",
		"updated_at":            now,
	})
}

func (s *AdminStore) RefreshActivation(ctx context.Context, id, tokenHash string, expiresAt, sentAt time.Time) error {
	return s.update(ctx, id, bson.M{
		"activation_token_hash": tokenHash,
		"activation_expires_at": expiresAt,
		"activation_sent_at":    sentAt,
		"updated_at":            sentAt,
	})
}

func (s *AdminStore) SetPassword(ctx context.Context, id, passwordHash string, activatedAt *time.Time, now time.Time) error {
	set := bson.M{
		"password_hash":         passwordHash,
		"email_verified":        true,
		"activation_token_hash": "",
		"updated_at":            now,
	}
	if activatedAt != nil {
		set["activated_at"] = *activatedAt
	}
	return s.update(ctx, id, set)
}

func (s *AdminStore) Delete(ctx context.Context, id string) error {
	parsed, err := objectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.DeleteOne(ctx, bson.M{"_id": parsed})
	if err != nil {
		return fmt.Errorf("store: delete admin: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *AdminStore) update(ctx context.Context, id string, set bson.M) error {
	parsed, err := objectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": set})
	if err != nil {
		if isDup(err) {
			return ErrEmailExists
		}
		return fmt.Errorf("store: update admin: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *AdminStore) findOne(ctx context.Context, filter bson.M) (*model.Admin, error) {
	var doc adminDoc
	if err := s.col.FindOne(ctx, filter).Decode(&doc); err != nil {
		return nil, decoded(err, "get admin")
	}
	return doc.toModel(), nil
}
