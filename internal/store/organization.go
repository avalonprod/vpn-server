package store

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/model"
)

type selectedServerDoc struct {
	Code     string  `bson:"code"`
	Name     string  `bson:"name"`
	City     string  `bson:"city"`
	Country  string  `bson:"country"`
	Price    float64 `bson:"price"`
	Currency string  `bson:"currency"`
}

type organizationDoc struct {
	ID              bson.ObjectID       `bson:"_id,omitempty"`
	Name            string              `bson:"name"`
	Email           string              `bson:"email"`
	OwnerID         bson.ObjectID       `bson:"owner_id"`
	TeamSize        int                 `bson:"team_size"`
	SelectedServers []selectedServerDoc `bson:"selected_servers"`
	TotalAmount     float64             `bson:"total_amount"`
	Currency        string              `bson:"currency"`
	CreatedAt       time.Time           `bson:"created_at"`
	UpdatedAt       time.Time           `bson:"updated_at"`
}

func (d organizationDoc) toModel() *model.Organization {
	servers := make([]model.SelectedServer, 0, len(d.SelectedServers))
	for _, s := range d.SelectedServers {
		servers = append(servers, model.SelectedServer{
			Code:     s.Code,
			Name:     s.Name,
			City:     s.City,
			Country:  s.Country,
			Price:    s.Price,
			Currency: s.Currency,
		})
	}

	return &model.Organization{
		ID:              d.ID.Hex(),
		Name:            d.Name,
		Email:           d.Email,
		OwnerID:         d.OwnerID.Hex(),
		TeamSize:        d.TeamSize,
		SelectedServers: servers,
		TotalAmount:     d.TotalAmount,
		Currency:        d.Currency,
		CreatedAt:       d.CreatedAt,
		UpdatedAt:       d.UpdatedAt,
	}
}

type OrganizationStore struct {
	col *mongo.Collection
}

func (s *OrganizationStore) Create(ctx context.Context, org *model.Organization) error {
	id, err := objectID(org.ID)
	if err != nil {
		return err
	}
	ownerID, err := objectID(org.OwnerID)
	if err != nil {
		return err
	}

	servers := make([]selectedServerDoc, 0, len(org.SelectedServers))
	for _, s := range org.SelectedServers {
		servers = append(servers, selectedServerDoc{
			Code:     s.Code,
			Name:     s.Name,
			City:     s.City,
			Country:  s.Country,
			Price:    s.Price,
			Currency: s.Currency,
		})
	}

	doc := organizationDoc{
		ID:              id,
		Name:            org.Name,
		Email:           org.Email,
		OwnerID:         ownerID,
		TeamSize:        org.TeamSize,
		SelectedServers: servers,
		TotalAmount:     org.TotalAmount,
		Currency:        org.Currency,
		CreatedAt:       org.CreatedAt,
		UpdatedAt:       org.UpdatedAt,
	}

	if _, err := s.col.InsertOne(ctx, doc); err != nil {
		return fmt.Errorf("store: create organization: %w", err)
	}
	return nil
}

func (s *OrganizationStore) GetByID(ctx context.Context, id string) (*model.Organization, error) {
	parsed, err := objectID(id)
	if err != nil {
		return nil, err
	}

	var doc organizationDoc
	if err := s.col.FindOne(ctx, bson.M{"_id": parsed}).Decode(&doc); err != nil {
		return nil, decoded(err, "get organization")
	}
	return doc.toModel(), nil
}

func (s *OrganizationStore) Delete(ctx context.Context, id string) error {
	parsed, err := objectID(id)
	if err != nil {
		return err
	}

	res, err := s.col.DeleteOne(ctx, bson.M{"_id": parsed})
	if err != nil {
		return fmt.Errorf("store: delete organization: %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}
