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

type serverDoc struct {
	ID             bson.ObjectID `bson:"_id,omitempty"`
	OrganizationID bson.ObjectID `bson:"organization_id"`
	Name           string        `bson:"name"`
	Country        string        `bson:"country"`
	City           string        `bson:"city"`
	Host           string        `bson:"host"`
	Port           int           `bson:"port"`
	PublicKey      string        `bson:"public_key"`
	Endpoint       string        `bson:"endpoint"`
	Status         string        `bson:"status"`
	MaxUsers       int           `bson:"max_users"`
	CreatedAt      time.Time     `bson:"created_at"`
	UpdatedAt      time.Time     `bson:"updated_at"`
}

func (d serverDoc) toModel() *model.Server {
	return &model.Server{
		ID:             d.ID.Hex(),
		OrganizationID: d.OrganizationID.Hex(),
		Name:           d.Name,
		Country:        d.Country,
		City:           d.City,
		Host:           d.Host,
		Port:           d.Port,
		PublicKey:      d.PublicKey,
		Endpoint:       d.Endpoint,
		Status:         model.ServerStatus(d.Status),
		MaxUsers:       d.MaxUsers,
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.UpdatedAt,
	}
}

type ServerUpdate struct {
	Name      *string
	Country   *string
	City      *string
	Host      *string
	Port      *int
	PublicKey *string
	Endpoint  *string
	Status    *model.ServerStatus
	MaxUsers  *int
	UpdatedAt time.Time
}

type ServerStore struct {
	col *mongo.Collection
}

func (s *ServerStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "organization_id", Value: 1}}},
	})
	return err
}

func (s *ServerStore) Create(ctx context.Context, srv *model.Server) error {
	id, err := objectID(srv.ID)
	if err != nil {
		return err
	}
	orgID, err := objectID(srv.OrganizationID)
	if err != nil {
		return err
	}

	doc := serverDoc{
		ID:             id,
		OrganizationID: orgID,
		Name:           srv.Name,
		Country:        srv.Country,
		City:           srv.City,
		Host:           srv.Host,
		Port:           srv.Port,
		PublicKey:      srv.PublicKey,
		Endpoint:       srv.Endpoint,
		Status:         string(srv.Status),
		MaxUsers:       srv.MaxUsers,
		CreatedAt:      srv.CreatedAt,
		UpdatedAt:      srv.UpdatedAt,
	}

	if _, err := s.col.InsertOne(ctx, doc); err != nil {
		return fmt.Errorf("store: create server: %w", err)
	}
	return nil
}

func (s *ServerStore) GetByID(ctx context.Context, orgID, id string) (*model.Server, error) {
	filter, err := scopedFilter(orgID, id)
	if err != nil {
		return nil, err
	}

	var doc serverDoc
	if err := s.col.FindOne(ctx, filter).Decode(&doc); err != nil {
		return nil, decoded(err, "get server")
	}
	return doc.toModel(), nil
}

func (s *ServerStore) ListByOrganization(ctx context.Context, orgID string) ([]model.Server, error) {
	parsed, err := objectID(orgID)
	if err != nil {
		return nil, err
	}

	cur, err := s.col.Find(ctx, bson.M{"organization_id": parsed},
		options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}))
	if err != nil {
		return nil, fmt.Errorf("store: list servers: %w", err)
	}

	var docs []serverDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("store: list servers: %w", err)
	}

	servers := make([]model.Server, 0, len(docs))
	for _, doc := range docs {
		servers = append(servers, *doc.toModel())
	}
	return servers, nil
}

func (s *ServerStore) CountByIDs(ctx context.Context, orgID string, ids []string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}

	parsedOrg, err := objectID(orgID)
	if err != nil {
		return 0, err
	}
	parsedIDs, err := objectIDs(ids)
	if err != nil {
		return 0, err
	}

	n, err := s.col.CountDocuments(ctx, bson.M{
		"_id":             bson.M{"$in": parsedIDs},
		"organization_id": parsedOrg,
	})
	if err != nil {
		return 0, fmt.Errorf("store: count servers: %w", err)
	}
	return n, nil
}

func (s *ServerStore) Update(ctx context.Context, orgID, id string, upd ServerUpdate) error {
	filter, err := scopedFilter(orgID, id)
	if err != nil {
		return err
	}

	set := bson.M{"updated_at": upd.UpdatedAt}
	if upd.Name != nil {
		set["name"] = *upd.Name
	}
	if upd.Country != nil {
		set["country"] = *upd.Country
	}
	if upd.City != nil {
		set["city"] = *upd.City
	}
	if upd.Host != nil {
		set["host"] = *upd.Host
	}
	if upd.Port != nil {
		set["port"] = *upd.Port
	}
	if upd.PublicKey != nil {
		set["public_key"] = *upd.PublicKey
	}
	if upd.Endpoint != nil {
		set["endpoint"] = *upd.Endpoint
	}
	if upd.Status != nil {
		set["status"] = string(*upd.Status)
	}
	if upd.MaxUsers != nil {
		set["max_users"] = *upd.MaxUsers
	}

	res, err := s.col.UpdateOne(ctx, filter, bson.M{"$set": set})
	if err != nil {
		return fmt.Errorf("store: update server: %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *ServerStore) Delete(ctx context.Context, orgID, id string) error {
	filter, err := scopedFilter(orgID, id)
	if err != nil {
		return err
	}

	res, err := s.col.DeleteOne(ctx, filter)
	if err != nil {
		return fmt.Errorf("store: delete server: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}
