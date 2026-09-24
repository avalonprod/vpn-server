package user

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type doc struct {
	ID                bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID    bson.ObjectID `bson:"organization_id"`
	Name              string        `bson:"name"`
	Email             string        `bson:"email"`
	EmailLC           string        `bson:"email_lc"`
	Contact           string        `bson:"contact,omitempty"`
	Role              string        `bson:"role"`
	Status            string        `bson:"status"`
	PasswordHash      string        `bson:"password_hash,omitempty"`
	AcceptedTerms     bool          `bson:"accepted_terms"`
	EmailVerified     bool          `bson:"email_verified"`
	VerifiedAt        *time.Time    `bson:"verified_at"`
	LastVisitAt       *time.Time    `bson:"last_visit_at,omitempty"`
	PasswordChangedAt time.Time     `bson:"password_changed_at"`
	SessionsClosedAt  *time.Time    `bson:"sessions_closed_at,omitempty"`

	DeviceLimit        int        `bson:"device_limit"`
	RemnawaveUUID      string     `bson:"rw_uuid,omitempty"`
	RemnawaveShortUUID string     `bson:"rw_short_uuid,omitempty"`
	RemnawaveUsername  string     `bson:"rw_username,omitempty"`
	SubToken           string     `bson:"sub_token,omitempty"`
	SubTokenAt         *time.Time `bson:"sub_token_at,omitempty"`
	LastCounterBytes   int64      `bson:"last_counter_bytes"`
	LastSampledAt      *time.Time `bson:"last_sampled_at,omitempty"`
	WelcomeSentAt      *time.Time `bson:"welcome_sent_at,omitempty"`
	SyncError          string     `bson:"sync_error,omitempty"`

	Dirty     bool       `bson:"dirty"`
	DirtyAt   *time.Time `bson:"dirty_at,omitempty"`
	CreatedAt time.Time  `bson:"created_at"`
	UpdatedAt time.Time  `bson:"updated_at"`
}

func (d doc) toModel() *User {
	return &User{
		ID:                 d.ID.Hex(),
		OrganizationID:     d.OrganizationID.Hex(),
		Name:               d.Name,
		Email:              d.Email,
		EmailLC:            d.EmailLC,
		Contact:            d.Contact,
		Role:               Role(d.Role),
		Status:             Status(d.Status),
		PasswordHash:       d.PasswordHash,
		AcceptedTerms:      d.AcceptedTerms,
		EmailVerified:      d.EmailVerified,
		VerifiedAt:         d.VerifiedAt,
		LastVisitAt:        d.LastVisitAt,
		PasswordChangedAt:  d.PasswordChangedAt,
		SessionsClosedAt:   d.SessionsClosedAt,
		DeviceLimit:        d.DeviceLimit,
		RemnawaveUUID:      d.RemnawaveUUID,
		RemnawaveShortUUID: d.RemnawaveShortUUID,
		RemnawaveUsername:  d.RemnawaveUsername,
		SubToken:           d.SubToken,
		SubTokenAt:         d.SubTokenAt,
		LastCounterBytes:   d.LastCounterBytes,
		LastSampledAt:      d.LastSampledAt,
		WelcomeSentAt:      d.WelcomeSentAt,
		Dirty:              d.Dirty,
		DirtyAt:            d.DirtyAt,
		CreatedAt:          d.CreatedAt,
		UpdatedAt:          d.UpdatedAt,
	}
}

type verificationDoc struct {
	UserID    bson.ObjectID `bson:"user_id"`
	CodeHash  string        `bson:"code_hash"`
	Attempts  int           `bson:"attempts"`
	ExpiresAt time.Time     `bson:"expires_at"`
	SentAt    time.Time     `bson:"sent_at"`
	CreatedAt time.Time     `bson:"created_at"`
}

func (d verificationDoc) toModel() *Verification {
	return &Verification{
		UserID:    d.UserID.Hex(),
		CodeHash:  d.CodeHash,
		ExpiresAt: d.ExpiresAt,
		SentAt:    d.SentAt,
		CreatedAt: d.CreatedAt,
	}
}

type inviteDoc struct {
	ID        bson.ObjectID `bson:"_id,omitempty"`
	UserID    bson.ObjectID `bson:"user_id"`
	TokenHash string        `bson:"token_hash"`
	ExpiresAt time.Time     `bson:"expires_at"`
	CreatedAt time.Time     `bson:"created_at"`
}

func (d inviteDoc) toModel() *Invite {
	return &Invite{
		ID:        d.ID.Hex(),
		UserID:    d.UserID.Hex(),
		TokenHash: d.TokenHash,
		ExpiresAt: d.ExpiresAt,
		CreatedAt: d.CreatedAt,
	}
}

type Store struct {
	users         *mongo.Collection
	verifications *mongo.Collection
	invites       *mongo.Collection
	resets        *mongo.Collection
}

func NewStore(db *mongo.Database) *Store {
	return &Store{
		users:         db.Collection("users"),
		verifications: db.Collection("verifications"),
		invites:       db.Collection("invites"),
		resets:        db.Collection("password_resets"),
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	if err := storage.EnsureIndexes(ctx, s.users, "user", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "email", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "email_lc", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys: bson.D{{Key: "sub_token", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"sub_token": bson.M{"$type": "string"}}),
		},
		{
			Keys: bson.D{{Key: "rw_username", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"rw_username": bson.M{"$type": "string"}}),
		},
	}); err != nil {
		return err
	}

	if err := storage.DropIndexes(ctx, s.verifications, "token_hash_1"); err != nil {
		return err
	}

	if err := storage.EnsureIndexes(ctx, s.verifications, "verification", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "user_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
	}); err != nil {
		return err
	}

	if err := storage.EnsureIndexes(ctx, s.invites, "invite", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "token_hash", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
	}); err != nil {
		return err
	}

	return storage.EnsureIndexes(ctx, s.resets, "password reset", []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "user_id", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "token_hash", Value: 1}},
			Options: options.Index().SetUnique(true),
		},
		{
			Keys:    bson.D{{Key: "expires_at", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0),
		},
	})
}

func (s *Store) Create(ctx context.Context, a *User) error {
	id, err := storage.ObjectID(a.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(a.OrganizationID)
	if err != nil {
		return err
	}

	if _, err := s.users.InsertOne(ctx, doc{
		ID:                id,
		OrganizationID:    orgID,
		Name:              a.Name,
		Email:             a.Email,
		EmailLC:           a.EmailLC,
		Contact:           a.Contact,
		Role:              string(a.Role),
		Status:            string(a.Status),
		PasswordHash:      a.PasswordHash,
		AcceptedTerms:     a.AcceptedTerms,
		EmailVerified:     a.EmailVerified,
		VerifiedAt:        a.VerifiedAt,
		PasswordChangedAt: a.PasswordChangedAt,
		DeviceLimit:       a.DeviceLimit,
		SubToken:          a.SubToken,
		SubTokenAt:        a.SubTokenAt,
		Dirty:             a.Dirty,
		DirtyAt:           a.DirtyAt,
		CreatedAt:         a.CreatedAt,
		UpdatedAt:         a.UpdatedAt,
	}); err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("user: create: %w", err)
	}
	return nil
}

func (s *Store) GetByID(ctx context.Context, id string) (*User, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}
	return s.findOne(ctx, bson.M{"_id": parsed})
}

func (s *Store) ExistingEmails(ctx context.Context, emails []string) (map[string]bool, error) {
	if len(emails) == 0 {
		return map[string]bool{}, nil
	}

	cur, err := s.users.Find(ctx,
		bson.M{"email_lc": bson.M{"$in": emails}},
		options.Find().SetProjection(bson.M{"email_lc": 1}))
	if err != nil {
		return nil, fmt.Errorf("user: existing emails: %w", err)
	}

	var docs []struct {
		EmailLC string `bson:"email_lc"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("user: existing emails: %w", err)
	}

	taken := make(map[string]bool, len(docs))
	for _, d := range docs {
		taken[d.EmailLC] = true
	}
	return taken, nil
}

func (s *Store) GetByEmail(ctx context.Context, email string) (*User, error) {
	return s.findOne(ctx, bson.M{"email_lc": email})
}

func (s *Store) GetBySubToken(ctx context.Context, token string) (*User, error) {
	if token == "" {
		return nil, storage.ErrNotFound
	}
	return s.findOne(ctx, bson.M{"sub_token": token})
}

func (s *Store) TouchLastVisit(ctx context.Context, id string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	if _, err := s.users.UpdateOne(ctx, bson.M{"_id": parsed},
		bson.M{"$set": bson.M{"last_visit_at": now}}); err != nil {
		return fmt.Errorf("user: touch last visit: %w", err)
	}
	return nil
}

func (s *Store) UpdateName(ctx context.Context, id, name string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.users.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"name":       name,
		"updated_at": now,
	}})
	if err != nil {
		return fmt.Errorf("user: update name: %w", err)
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

	res, err := s.users.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"password_hash":       passwordHash,
		"password_changed_at": now,
		"updated_at":          now,
	}})
	if err != nil {
		return fmt.Errorf("user: update password: %w", err)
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

	res, err := s.users.UpdateOne(ctx, bson.M{"_id": parsed}, bson.M{"$set": bson.M{
		"email_verified": true,
		"verified_at":    now,
		"updated_at":     now,
	}})
	if err != nil {
		return fmt.Errorf("user: mark verified: %w", err)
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

	res, err := s.users.DeleteOne(ctx, bson.M{"_id": parsed})
	if err != nil {
		return fmt.Errorf("user: delete: %w", err)
	}
	if res.DeletedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) UpsertVerification(ctx context.Context, v *Verification) error {
	userID, err := storage.ObjectID(v.UserID)
	if err != nil {
		return err
	}

	if _, err := s.verifications.UpdateOne(ctx,
		bson.M{"user_id": userID},
		bson.M{
			"$set": bson.M{
				"code_hash":  v.CodeHash,
				"attempts":   0,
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

func (s *Store) GetVerification(ctx context.Context, userID string) (*Verification, error) {
	parsed, err := storage.ObjectID(userID)
	if err != nil {
		return nil, err
	}

	var d verificationDoc
	if err := s.verifications.FindOne(ctx, bson.M{"user_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get verification")
	}
	return d.toModel(), nil
}

func (s *Store) ConsumeVerification(ctx context.Context, userID, codeHash string, maxAttempts int, now time.Time) (*Verification, error) {
	parsed, err := storage.ObjectID(userID)
	if err != nil {
		return nil, err
	}
	if codeHash == "" {
		return nil, storage.ErrNotFound
	}

	var d verificationDoc
	err = s.verifications.FindOneAndDelete(ctx, bson.M{
		"user_id":    parsed,
		"code_hash":  codeHash,
		"attempts":   bson.M{"$lt": maxAttempts},
		"expires_at": bson.M{"$gt": now},
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "consume verification")
	}
	return d.toModel(), nil
}

func (s *Store) FailVerificationAttempt(ctx context.Context, userID string, maxAttempts int) error {
	parsed, err := storage.ObjectID(userID)
	if err != nil {
		return err
	}

	var d verificationDoc
	err = s.verifications.FindOneAndUpdate(ctx,
		bson.M{"user_id": parsed},
		bson.M{"$inc": bson.M{"attempts": 1}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("verification: fail attempt: %w", err)
	}

	if d.Attempts < maxAttempts {
		return nil
	}
	if _, err := s.verifications.DeleteOne(ctx, bson.M{"user_id": parsed}); err != nil {
		return fmt.Errorf("verification: burn code: %w", err)
	}
	return nil
}

func (s *Store) CreateInvite(ctx context.Context, invite *Invite) error {
	id, err := storage.ObjectID(invite.ID)
	if err != nil {
		return err
	}
	userID, err := storage.ObjectID(invite.UserID)
	if err != nil {
		return err
	}

	if _, err := s.invites.InsertOne(ctx, inviteDoc{
		ID:        id,
		UserID:    userID,
		TokenHash: invite.TokenHash,
		ExpiresAt: invite.ExpiresAt,
		CreatedAt: invite.CreatedAt,
	}); err != nil {
		return fmt.Errorf("invite: create: %w", err)
	}
	return nil
}

func (s *Store) DeleteInvites(ctx context.Context, userID string) error {
	parsed, err := storage.ObjectID(userID)
	if err != nil {
		return err
	}

	if _, err := s.invites.DeleteMany(ctx, bson.M{"user_id": parsed}); err != nil {
		return fmt.Errorf("invite: delete: %w", err)
	}
	return nil
}

func (s *Store) ChangeRole(ctx context.Context, id string, role Role, status Status,
	clear []string, now time.Time) error {

	change := bson.M{"$set": bson.M{
		"role":       string(role),
		"status":     string(status),
		"updated_at": now,
		"dirty":      true,
		"dirty_at":   now,
	}}

	if len(clear) > 0 {
		unset := bson.M{}
		for _, field := range clear {
			unset[field] = ""
		}
		change["$unset"] = unset
	}
	return s.patch(ctx, id, change)
}

func (s *Store) Activate(ctx context.Context, id, name, passwordHash string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}
	result, err := s.users.UpdateOne(ctx, bson.M{
		"_id":    parsed,
		"status": string(StatusInvited),
		"role":   bson.M{"$in": bson.A{string(RoleAdmin), string(RoleOwner)}},
	}, bson.M{"$set": bson.M{
		"name":                name,
		"password_hash":       passwordHash,
		"password_changed_at": now,
		"status":              string(StatusActive),
		"email_verified":      true,
		"verified_at":         now,
		"updated_at":          now,
		"dirty":               true,
		"dirty_at":            now,
	}})
	if err != nil {
		return fmt.Errorf("user: activate invitation: %w", err)
	}
	if result.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) CountAwaitingWelcome(ctx context.Context, orgID string) (int64, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return 0, err
	}

	count, err := s.users.CountDocuments(ctx, bson.M{
		"organization_id": parsed,
		"role":            string(RoleUser),
		"status":          string(StatusActive),
		"rw_uuid":         bson.M{"$exists": true, "$ne": ""},
		"welcome_sent_at": bson.M{"$exists": false},
	})
	if err != nil {
		return 0, fmt.Errorf("user: count awaiting welcome: %w", err)
	}
	return count, nil
}

func (s *Store) ClaimWelcome(ctx context.Context, retryAfter time.Duration, now time.Time) (*User, error) {
	var d doc
	err := s.users.FindOneAndUpdate(ctx,
		bson.M{
			"role":            string(RoleUser),
			"status":          string(StatusActive),
			"rw_uuid":         bson.M{"$exists": true, "$ne": ""},
			"welcome_sent_at": bson.M{"$exists": false},
			"$or": []bson.M{
				{"welcome_attempt_at": bson.M{"$exists": false}},
				{"welcome_attempt_at": bson.M{"$lt": now.Add(-retryAfter)}},
			},
		},
		bson.M{"$set": bson.M{"welcome_attempt_at": now}},
		options.FindOneAndUpdate().
			SetSort(bson.D{{Key: "created_at", Value: 1}}).
			SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "claim welcome")
	}
	return d.toModel(), nil
}

func (s *Store) MarkWelcomeSent(ctx context.Context, id string, now time.Time) error {
	return s.patch(ctx, id, bson.M{
		"$set":   bson.M{"welcome_sent_at": now},
		"$unset": bson.M{"welcome_attempt_at": ""},
	})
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

func (s *Store) DeleteInvite(ctx context.Context, id string) (*Invite, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return nil, err
	}

	var d inviteDoc
	if err := s.invites.FindOneAndDelete(ctx, bson.M{"_id": parsed}).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "delete invite")
	}
	return d.toModel(), nil
}

func (s *Store) ConsumeInvite(ctx context.Context, id, tokenHash string, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}
	if tokenHash == "" {
		return storage.ErrNotFound
	}
	if err := s.invites.FindOneAndDelete(ctx, bson.M{
		"_id":        parsed,
		"token_hash": tokenHash,
		"expires_at": bson.M{"$gt": now},
	}).Err(); err != nil {
		return storage.Decoded(err, "consume invite")
	}
	return nil
}

func (s *Store) patch(ctx context.Context, id string, change bson.M) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	res, err := s.users.UpdateOne(ctx, bson.M{"_id": parsed}, change)
	if err != nil {
		if storage.IsDuplicate(err) {
			return storage.ErrDuplicate
		}
		return fmt.Errorf("user: update: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) findOne(ctx context.Context, filter bson.M) (*User, error) {
	var d doc
	if err := s.users.FindOne(ctx, filter).Decode(&d); err != nil {
		return nil, storage.Decoded(err, "get user")
	}
	return d.toModel(), nil
}

func skipFor(page, perPage int) int64 {
	skip := (int64(page) - 1) * int64(perPage)
	if skip < 0 {
		return 0
	}
	return skip
}

func (s *Store) List(ctx context.Context, params ListParams) ([]User, int64, error) {
	orgID, err := storage.ObjectID(params.OrganizationID)
	if err != nil {
		return nil, 0, err
	}

	filter := bson.M{
		"organization_id": orgID,
		"status":          bson.M{"$ne": string(StatusRemoved)},
	}
	switch params.Role {
	case RoleAdmin:
		filter["role"] = bson.M{"$in": bson.A{string(RoleOwner), string(RoleAdmin)}}
	case RoleUser:
		filter["role"] = string(RoleUser)
	}
	if params.Query != "" {
		needle := regexp.QuoteMeta(strings.ToLower(params.Query))
		filter["$or"] = []bson.M{
			{"email_lc": bson.Regex{Pattern: needle}},
			{"name": bson.Regex{Pattern: needle, Options: "i"}},
		}
	}

	total, err := s.users.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("user: count: %w", err)
	}

	cur, err := s.users.Find(ctx, filter,
		options.Find().
			SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
			SetSkip(skipFor(params.Page, params.PerPage)).
			SetLimit(int64(params.PerPage)))
	if err != nil {
		return nil, 0, fmt.Errorf("user: list: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, 0, fmt.Errorf("user: list: %w", err)
	}

	users := make([]User, 0, len(docs))
	for _, d := range docs {
		users = append(users, *d.toModel())
	}
	return users, total, nil
}

func (s *Store) CountProvisioned(ctx context.Context, orgID string) (total, provisioned int64, err error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return 0, 0, err
	}

	live := bson.M{"organization_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}}

	total, err = s.users.CountDocuments(ctx, live)
	if err != nil {
		return 0, 0, fmt.Errorf("user: count: %w", err)
	}

	provisioned, err = s.users.CountDocuments(ctx,
		bson.M{"organization_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)},
			"rw_uuid": bson.M{"$exists": true, "$ne": ""}})
	if err != nil {
		return 0, 0, fmt.Errorf("user: count provisioned: %w", err)
	}
	return total, provisioned, nil
}

func (s *Store) CountActive(ctx context.Context, orgID string) (int64, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return 0, err
	}

	count, err := s.users.CountDocuments(ctx,
		bson.M{"organization_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}})
	if err != nil {
		return 0, fmt.Errorf("user: count active: %w", err)
	}
	return count, nil
}

func (s *Store) Update(ctx context.Context, id string, fields bson.M, now time.Time) error {
	fields["updated_at"] = now
	fields["dirty"] = true
	fields["dirty_at"] = now
	return s.patch(ctx, id, bson.M{"$set": fields})
}

func (s *Store) SetProvisioned(ctx context.Context, id, rwUUID, rwShortUUID, rwUsername string, now time.Time) error {
	if rwUUID == "" || rwShortUUID == "" {
		return fmt.Errorf("user: refusing to store an empty panel id for %s", id)
	}

	return s.patch(ctx, id, bson.M{
		"$set": bson.M{
			"rw_uuid":       rwUUID,
			"rw_short_uuid": rwShortUUID,
			"rw_username":   rwUsername,
			"synced_at":     now,
		},
		"$unset": bson.M{"sync_error": ""},
	})
}

func (s *Store) MarkRemoved(ctx context.Context, id string, now time.Time) (bool, error) {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return false, err
	}

	tombstone := bson.M{"$concat": bson.A{
		"removed+", bson.M{"$toString": "$_id"}, "@removed.invalid",
	}}

	res, err := s.users.UpdateOne(ctx,
		bson.M{"_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}},
		mongo.Pipeline{{{Key: "$set", Value: bson.M{
			"status":        string(StatusRemoved),
			"updated_at":    now,
			"dirty":         true,
			"dirty_at":      now,
			"removed_email": "$email",
			"email":         tombstone,
			"email_lc":      tombstone,
		}}}})
	if err != nil {
		return false, fmt.Errorf("user: mark removed: %w", err)
	}
	return res.ModifiedCount > 0, nil
}

func (s *Store) CloseSessions(ctx context.Context, id string, now time.Time) error {
	return s.patch(ctx, id, bson.M{"$set": bson.M{"sessions_closed_at": now}})
}

func (s *Store) TouchSampled(ctx context.Context, id string, now time.Time) error {
	return s.patch(ctx, id, bson.M{"$set": bson.M{"last_sampled_at": now}})
}

func (s *Store) TouchSynced(ctx context.Context, id string, now time.Time) error {
	return s.patch(ctx, id, bson.M{
		"$set":   bson.M{"synced_at": now},
		"$unset": bson.M{"sync_error": ""},
	})
}

func (s *Store) SetSyncError(ctx context.Context, id, reason string) error {
	return s.patch(ctx, id, bson.M{"$set": bson.M{"sync_error": reason}})
}

func (s *Store) SyncFailures(ctx context.Context, orgID string) (int64, string, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return 0, "", err
	}

	filter := bson.M{
		"organization_id": parsed,
		"status":          bson.M{"$ne": string(StatusRemoved)},
		"sync_error":      bson.M{"$exists": true, "$ne": ""},
	}

	count, err := s.users.CountDocuments(ctx, filter)
	if err != nil {
		return 0, "", fmt.Errorf("user: count sync failures: %w", err)
	}
	if count == 0 {
		return 0, "", nil
	}

	var d doc
	if err := s.users.FindOne(ctx, filter).Decode(&d); err != nil {
		return count, "", nil
	}
	return count, d.SyncError, nil
}

func (s *Store) ClearProvisioned(ctx context.Context, id string, now time.Time) error {
	return s.patch(ctx, id, bson.M{
		"$unset": bson.M{"rw_uuid": "", "rw_short_uuid": "", "rw_username": "",
			"sub_token": "", "sub_token_at": ""},
		"$set": bson.M{"synced_at": now, "updated_at": now},
	})
}

func (s *Store) SetUsageCursor(ctx context.Context, id string, counter int64, now time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}
	observed := bson.M{"$gt": bson.A{counter, 0}}
	changed := bson.M{"$and": bson.A{observed, bson.M{"$ne": bson.A{counter, bson.M{"$ifNull": bson.A{"$last_counter_bytes", 0}}}}}}
	res, err := s.users.UpdateOne(ctx, bson.M{"_id": parsed}, mongo.Pipeline{{{Key: "$set", Value: bson.M{
		"last_counter_bytes": counter, "last_sampled_at": now, "vpn_observed_at": now,
		"first_vpn_activity_at": bson.M{"$cond": bson.A{observed, bson.M{"$ifNull": bson.A{"$first_vpn_activity_at", now}}, "$first_vpn_activity_at"}},
		"last_vpn_activity_at":  bson.M{"$cond": bson.A{changed, now, "$last_vpn_activity_at"}},
	}}}})
	if err != nil {
		return fmt.Errorf("user: set usage cursor: %w", err)
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}

func (s *Store) ClaimDirty(ctx context.Context) (*User, error) {
	var d doc
	err := s.users.FindOneAndUpdate(ctx,
		bson.M{"dirty": true},
		bson.M{"$set": bson.M{"dirty": false}},
		options.FindOneAndUpdate().
			SetSort(bson.D{{Key: "dirty_at", Value: 1}}).
			SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "claim dirty user")
	}
	return d.toModel(), nil
}

func (s *Store) MarkDirty(ctx context.Context, id string, now time.Time) error {
	return s.patch(ctx, id, bson.M{"$set": bson.M{
		"dirty": true, "dirty_at": now, "updated_at": now,
	}})
}

func (s *Store) MarkDirtyAll(ctx context.Context, ids []string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}

	parsed := make([]bson.ObjectID, 0, len(ids))
	for _, id := range ids {
		objectID, err := storage.ObjectID(id)
		if err != nil {
			return err
		}
		parsed = append(parsed, objectID)
	}

	if _, err := s.users.UpdateMany(ctx,
		bson.M{"_id": bson.M{"$in": parsed}},
		bson.M{"$set": bson.M{"dirty": true, "dirty_at": now, "updated_at": now}}); err != nil {
		return fmt.Errorf("user: mark dirty: %w", err)
	}
	return nil
}

func (s *Store) MarkOrganizationDirty(ctx context.Context, orgID string, now time.Time) error {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return err
	}

	if _, err := s.users.UpdateMany(ctx,
		bson.M{"organization_id": parsed, "status": bson.M{"$ne": string(StatusRemoved)}},
		bson.M{"$set": bson.M{"dirty": true, "dirty_at": now, "updated_at": now}}); err != nil {
		return fmt.Errorf("user: mark organization dirty: %w", err)
	}
	return nil
}

func (s *Store) ListForUsage(ctx context.Context, limit int) ([]User, error) {
	cur, err := s.users.Find(ctx,
		bson.M{"rw_uuid": bson.M{"$exists": true, "$ne": ""}},
		options.Find().SetLimit(int64(limit)).SetSort(bson.D{{Key: "last_sampled_at", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("user: list for usage: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("user: list for usage: %w", err)
	}

	users := make([]User, 0, len(docs))
	for _, d := range docs {
		users = append(users, *d.toModel())
	}
	return users, nil
}

func (s *Store) ListStale(ctx context.Context, limit int) ([]User, error) {
	cur, err := s.users.Find(ctx,
		bson.M{"$expr": bson.M{"$or": bson.A{
			bson.M{"$eq": bson.A{bson.M{"$type": "$synced_at"}, "missing"}},
			bson.M{"$gt": bson.A{"$updated_at", "$synced_at"}},
		}}},
		options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("user: list stale: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("user: list stale: %w", err)
	}

	users := make([]User, 0, len(docs))
	for _, d := range docs {
		users = append(users, *d.toModel())
	}
	return users, nil
}

func (s *Store) Watch(ctx context.Context, resumeToken bson.Raw) (*mongo.ChangeStream, error) {
	pipeline := mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "operationType", Value: bson.D{
			{Key: "$in", Value: bson.A{"insert", "update", "replace"}},
		}}}}},
	}

	opts := options.ChangeStream()
	if len(resumeToken) > 0 {
		opts.SetResumeAfter(resumeToken)
	}

	stream, err := s.users.Watch(ctx, pipeline, opts)
	if err != nil {
		return nil, fmt.Errorf("user: watch: %w", err)
	}
	return stream, nil
}
