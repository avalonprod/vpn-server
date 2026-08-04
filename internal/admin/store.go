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
	RefreshToken string    `bson:"refresh_token"`
	ExpiresAt    time.Time `bson:"expires_at"`
}

type doc struct {
	ID             bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	Name           string        `bson:"name"`
	Email          string        `bson:"email"`
	PasswordHash   string        `bson:"password_hash"`
	Role           string        `bson:"role"`
	Permissions    []string      `bson:"permissions"`
	AcceptedTerms  bool          `bson:"accepted_terms"`
	EmailVerified  bool          `bson:"email_verified"`
	VerifiedAt     *time.Time    `bson:"verified_at"`
	Session        *sessionDoc   `bson:"session,omitempty"`
	LastVisitAt    *time.Time    `bson:"last_visit_at,omitempty"`
	CreatedAt      time.Time     `bson:"created_at"`
	UpdatedAt      time.Time     `bson:"updated_at"`
}

func (d doc) toModel() *Admin {
	return &Admin{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Name:           d.Name,
		Email:          d.Email,
		PasswordHash:   d.PasswordHash,
		Role:           Role(d.Role),
		Permissions:    toPermissions(d.Permissions),
		AcceptedTerms:  d.AcceptedTerms,
		EmailVerified:  d.EmailVerified,
		VerifiedAt:     d.VerifiedAt,
		LastVisitAt:    d.LastVisitAt,
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.UpdatedAt,
	}
}

type verificationDoc struct {
	AdminID   bson.ObjectID `bson:"admin_id"`
	TokenHash string        `bson:"token_hash"`
	ExpiresAt time.Time     `bson:"expires_at"`
	SentAt    time.Time     `bson:"sent_at"`
	CreatedAt time.Time     `bson:"created_at"`
}

func (d verificationDoc) toModel() *Verification {
	return &Verification{
		AdminID:   d.AdminID.Hex(),
		TokenHash: d.TokenHash,
		ExpiresAt: d.ExpiresAt,
		SentAt:    d.SentAt,
		CreatedAt: d.CreatedAt,
	}
}

type inviteDoc struct {
	ID             bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	Email          string        `bson:"email"`
	Permissions    []string      `bson:"permissions"`
	TokenHash      string        `bson:"token_hash"`
	InvitedBy      bson.ObjectID `bson:"invited_by"`
	ExpiresAt      time.Time     `bson:"expires_at"`
	CreatedAt      time.Time     `bson:"created_at"`
}

func (d inviteDoc) toModel() *Invite {
	return &Invite{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Email:          d.Email,
		Permissions:    toPermissions(d.Permissions),
		TokenHash:      d.TokenHash,
		InvitedBy:      d.InvitedBy.Hex(),
		ExpiresAt:      d.ExpiresAt,
		CreatedAt:      d.CreatedAt,
	}
}

func toPermissions(in []string) []Permission {
	out := make([]Permission, 0, len(in))
	for _, p := range in {
		out = append(out, Permission(p))
	}
	return out
}

func toStrings(in []Permission) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		out = append(out, string(p))
	}
	return out
}

type Store struct {
	admins        *mongo.Collection
	verifications *mongo.Collection
	invites       *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{
		admins:        db.Collection("admins"),
		verifications: db.Collection("verifications"),
		invites:       db.Collection("invites"),
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	if _, err := s.admins.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "email", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "session.refresh_token", Value: 1}},
			Options: options.Index().SetSparse(true),
		},
	}); err != nil {
		return fmt.Errorf("admin: ensure indexes: %w", err)
	}

	if _, err := s.verifications.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "token_hash", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "admin_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
	}); err != nil {
		return fmt.Errorf("verification: ensure indexes: %w", err)
	}

	if _, err := s.invites.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "token_hash", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
	}); err != nil {
		return fmt.Errorf("invite: ensure indexes: %w", err)
	}
	return nil
}

func (s *Store) Create(ctx context.Context, a *Admin) error {
	id, err := storage.ObjectID(a.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(a.OrganizationID)
	if err != nil {
		return err
	}

	if _, err := s.admins.InsertOne(ctx, doc{
		ID:             id,
		OrganizationID: orgID,
		Name:           a.Name,
		Email:          a.Email,
		PasswordHash:   a.PasswordHash,
		Role:           string(a.Role),
		Permissions:    toStrings(a.Permissions),
		AcceptedTerms:  a.AcceptedTerms,
		EmailVerified:  a.EmailVerified,
		VerifiedAt:     a.VerifiedAt,
		CreatedAt:      a.CreatedAt,
		UpdatedAt:      a.UpdatedAt,
	}); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("admin: create: %w", err)
	}
	return nil
}

func (s *Store) GetByID(ctx context.Context, id string) (*Admin, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}
	return s.findOne(ctx, bson.M{"_id": parsed})
}

func (s *Store) GetByEmail(ctx context.Context, email string) (*Admin, error) {
	return s.findOne(ctx, bson.M{"email": email})
}

func (s *Store) GetByRefreshToken(ctx context.Context, refreshToken string, now time.Time) (*Admin, error) {
	if refreshToken == "" {
		return nil, storage.ErrNotFound
	}
	return s.findOne(ctx, bson.M{
		"session.refresh_token": refreshToken,
		"session.expires_at":    bson.M{"$gt": now},
	})
}

func (s *Store) SetSession(ctx context.Context, id string, session Session, lastVisitAt time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.admins.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"session": sessionDoc{
			RefreshToken: session.RefreshToken,
			ExpiresAt:    session.ExpiresAt,
		},
		"last_visit_at": lastVisitAt,
		"updated_at":    lastVisitAt,
	}})
	if err != nil {
		return fmt.Errorf("admin: set session: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) ClearSession(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return storage.ErrNotFound
	}

	res, err := s.admins.UpdateOne(ctx,
		bson.M{"session.refresh_token": refreshToken},
		bson.M{"$unset": bson.M{"session": ""}})
	if err != nil {
		return fmt.Errorf("admin: clear session: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateName(ctx context.Context, id, name string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.admins.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"name":       name,
		"updated_at": now,
	}})
	if err != nil {
		return fmt.Errorf("admin: update name: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) UpdatePassword(ctx context.Context, id, passwordHash string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.admins.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"password_hash": passwordHash,
		"updated_at":    now,
	}})
	if err != nil {
		return fmt.Errorf("admin: update password: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) MarkVerified(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.admins.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"email_verified": true,
		"verified_at":    now,
		"updated_at":     now,
	}})
	if err != nil {
		return fmt.Errorf("admin: mark verified: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) Delete(ctx context.Context, id string) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.admins.DeleteOne(ctx, bson.M{"_id": parsed})
	if err != nil {
		return fmt.Errorf("admin: delete: %w", err)
	}
	if res.DeletedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) UpsertVerification(ctx context.Context, v *Verification) error {
	adminID, err := storage.ObjectID(v.AdminID)
	if err != nil {
		return err
	}

	if _, err := s.verifications.UpdateOne(ctx,
		bson.M{"admin_id": adminID},
		bson.M{
			"$set": bson.M{
				"token_hash": v.TokenHash,
				"expires_at": v.ExpiresAt,
				"sent_at":    v.SentAt,
			},
			"$setOnInsert": bson.M{"created_at": v.CreatedAt},
		},
		options.UpdateOne().SetUpsert(true)); err != nil {
		return fmt.Errorf("verification: upsert: %w", err)
	}
	return nil
}

func (s *Store) GetVerification(ctx context.Context, adminID string) (*Verification, error) {
	parsed, err := storage.ObjectID(adminID)
	if err != nil {
		return nil, err
	}

	var d verificationDoc
	if err := s.verifications.FindOne(ctx, bson.M{"admin_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get verification")
	}
	return d.toModel(), nil
}

func (s *Store) ConsumeVerification(ctx context.Context, tokenHash string, now time.Time) (*Verification, error) {
	if tokenHash == "" {
		return nil, storage.ErrNotFound
	}

	var d verificationDoc
	err := s.verifications.FindOneAndDelete(ctx, bson.M{
		"token_hash": tokenHash,
		"expires_at": bson.M{"$gt": now},
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "consume verification")
	}
	return d.toModel(), nil
}

func (s *Store) ListByOrganization(ctx context.Context, orgID string) ([]Admin, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.admins.Find(ctx, bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("admin: list: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("admin: list: %w", err)
	}

	admins := make([]Admin, 0, len(docs))
	for _, d := range docs {
		admins = append(admins, *d.toModel())
	}
	return admins, nil
}

func (s *Store) UpdatePermissions(ctx context.Context, id string, permissions []Permission, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.admins.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"permissions": toStrings(permissions),
		"updated_at":  now,
	}})
	if err != nil {
		return fmt.Errorf("admin: update permissions: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) CreateInvite(ctx context.Context, invite *Invite) error {
	id, err := storage.ObjectID(invite.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(invite.OrganizationID)
	if err != nil {
		return err
	}
	invitedBy, err := storage.ObjectID(invite.InvitedBy)
	if err != nil {
		return err
	}

	if _, err := s.invites.InsertOne(ctx, inviteDoc{
		ID:             id,
		OrganizationID: orgID,
		Email:          invite.Email,
		Permissions:    toStrings(invite.Permissions),
		TokenHash:      invite.TokenHash,
		InvitedBy:      invitedBy,
		ExpiresAt:      invite.ExpiresAt,
		CreatedAt:      invite.CreatedAt,
	}); err != nil {
		return fmt.Errorf("invite: create: %w", err)
	}
	return nil
}

func (s *Store) ListInvites(ctx context.Context, orgID string) ([]Invite, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.invites.Find(ctx, bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("invite: list: %w", err)
	}

	var docs []inviteDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("invite: list: %w", err)
	}

	invites := make([]Invite, 0, len(docs))
	for _, d := range docs {
		invites = append(invites, *d.toModel())
	}
	return invites, nil
}

func (s *Store) GetInviteByTokenHash(ctx context.Context, tokenHash string, now time.Time) (*Invite, error) {
	if tokenHash == "" {
		return nil, storage.ErrNotFound
	}

	var d inviteDoc
	err := s.invites.FindOne(ctx, bson.M{
		"token_hash": tokenHash,
		"expires_at": bson.M{"$gt": now},
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "get invite")
	}
	return d.toModel(), nil
}

func (s *Store) DeleteInvite(ctx context.Context, orgID, id string) (*Invite, error) {
	parsedOrg, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}
	parsedID, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d inviteDoc
	if err := s.invites.FindOneAndDelete(ctx,
		bson.M{"_id": parsedID, "organization_id": parsedOrg}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "delete invite")
	}
	return d.toModel(), nil
}

func (s *Store) findOne(ctx context.Context, filter bson.M) (*Admin, error) {
	var d doc
	if err := s.admins.FindOne(ctx, filter).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get admin")
	}
	return d.toModel(), nil
}
