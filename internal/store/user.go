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

type wireGuardDoc struct {
	PrivateKey string `bson:"private_key"`
	PublicKey  string `bson:"public_key"`
	Address    string `bson:"address"`
	DNS        string `bson:"dns"`
	AllowedIPs string `bson:"allowed_ips"`
}

type userDoc struct {
	ID             bson.ObjectID   `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID   `bson:"organization_id"`
	Name           string          `bson:"name"`
	Email          string          `bson:"email"`
	Config         wireGuardDoc    `bson:"config"`
	ServerIDs      []bson.ObjectID `bson:"server_ids"`
	CreatedAt      time.Time       `bson:"created_at"`
	UpdatedAt      time.Time       `bson:"updated_at"`
}

func (d userDoc) toModel() *model.User {
	return &model.User{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Name:           d.Name,
		Email:          d.Email,
		Config: model.WireGuardConfig{
			PrivateKey: d.Config.PrivateKey,
			PublicKey:  d.Config.PublicKey,
			Address:    d.Config.Address,
			DNS:        d.Config.DNS,
			AllowedIPs: d.Config.AllowedIPs,
		},
		ServerIDs: hexIDs(d.ServerIDs),
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}
}

func configDoc(c model.WireGuardConfig) wireGuardDoc {
	return wireGuardDoc{
		PrivateKey: c.PrivateKey,
		PublicKey:  c.PublicKey,
		Address:    c.Address,
		DNS:        c.DNS,
		AllowedIPs: c.AllowedIPs,
	}
}

type UserUpdate struct {
	Name      *string
	Email     *string
	Config    *model.WireGuardConfig
	ServerIDs *[]string
	UpdatedAt time.Time
}

type UserStore struct {
	col *mongo.Collection
}

func (s *UserStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys: bson.D{
				{Key: "organization_id", Value: 1},
				{Key: "email", Value: 1},
			},
			Options: options.Index().SetUnique(true),
		},
	})
	return err
}

func (s *UserStore) Create(ctx context.Context, user *model.User) error {
	id, err := objectID(user.ID)
	if err != nil {
		return err
	}
	orgID, err := objectID(user.OrganizationID)
	if err != nil {
		return err
	}
	serverIDs, err := objectIDs(user.ServerIDs)
	if err != nil {
		return err
	}

	doc := userDoc{
		ID:             id,
		OrganizationID: orgID,
		Name:           user.Name,
		Email:          user.Email,
		Config:         configDoc(user.Config),
		ServerIDs:      serverIDs,
		CreatedAt:      user.CreatedAt,
		UpdatedAt:      user.UpdatedAt,
	}

	if _, err := s.col.InsertOne(ctx, doc); err != nil {
		if isDup(err) {
			return ErrEmailExists
		}
		return fmt.Errorf("store: create user: %w", err)
	}
	return nil
}

func (s *UserStore) GetByID(ctx context.Context, orgID, id string) (*model.User, error) {
	filter, err := scopedFilter(orgID, id)
	if err != nil {
		return nil, err
	}

	var doc userDoc
	if err := s.col.FindOne(ctx, filter).Decode(&doc); err != nil {
		return nil, decoded(err, "get user")
	}
	return doc.toModel(), nil
}

func (s *UserStore) ListByOrganization(ctx context.Context, orgID string) ([]model.User, error) {
	parsed, err := objectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.col.Find(ctx, bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list users: %w", err)
	}

	var docs []userDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("store: list users: %w", err)
	}

	users := make([]model.User, 0, len(docs))
	for _, doc := range docs {
		users = append(users, *doc.toModel())
	}
	return users, nil
}

func (s *UserStore) Update(ctx context.Context, orgID, id string, upd UserUpdate) error {
	filter, err := scopedFilter(orgID, id)
	if err != nil {
		return err
	}

	set := bson.M{"updated_at": upd.UpdatedAt}
	if upd.Name != nil {
		set["name"] = *upd.Name
	}
	if upd.Email != nil {
		set["email"] = *upd.Email
	}
	if upd.Config != nil {
		set["config"] = configDoc(*upd.Config)
	}
	if upd.ServerIDs != nil {
		serverIDs, err := objectIDs(*upd.ServerIDs)
		if err != nil {
			return err
		}
		set["server_ids"] = serverIDs
	}

	res, err := s.col.UpdateOne(ctx, filter, bson.M{"$set": set})
	if err != nil {
		if isDup(err) {
			return ErrEmailExists
		}
		return fmt.Errorf("store: update user: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *UserStore) Delete(ctx context.Context, orgID, id string) error {
	filter, err := scopedFilter(orgID, id)
	if err != nil {
		return err
	}

	res, err := s.col.DeleteOne(ctx, filter)
	if err != nil {
		return fmt.Errorf("store: delete user: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func scopedFilter(orgID, id string) (bson.M, error) {
	parsedOrg, err := objectID(orgID)
	if err != nil {
		return nil, err
	}
	parsedID, err := objectID(id)
	if err != nil {
		return nil, err
	}
	return bson.M{"_id": parsedID, "organization_id": parsedOrg}, nil
}
