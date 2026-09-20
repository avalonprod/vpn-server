package billing

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
)

type planRequestDoc struct {
	TelegramNotice   *planRequestNoticeDoc `bson:"telegram_notice,omitempty"`
	ID               bson.ObjectID         `bson:"_id"`
	OrganizationID   bson.ObjectID         `bson:"organization_id"`
	OrganizationName string                `bson:"organization_name"`
	TeamSize         int                   `bson:"team_size,omitempty"`
	UserID           bson.ObjectID         `bson:"user_id"`
	UserName         string                `bson:"user_name"`
	UserEmail        string                `bson:"user_email"`
	UserContact      string                `bson:"user_contact,omitempty"`
	Status           string                `bson:"status"`
	CreatedAt        time.Time             `bson:"created_at"`
	NotifiedAt       *time.Time            `bson:"notified_at,omitempty"`
}

func (d planRequestDoc) toModel() *PlanRequest {
	return &PlanRequest{
		ID:               d.ID.Hex(),
		OrganizationID:   d.OrganizationID.Hex(),
		OrganizationName: d.OrganizationName,
		TeamSize:         d.TeamSize,
		Requester: Requester{
			ID:      d.UserID.Hex(),
			Name:    d.UserName,
			Email:   d.UserEmail,
			Contact: d.UserContact,
		},
		Status:     PlanRequestStatus(d.Status),
		CreatedAt:  d.CreatedAt,
		NotifiedAt: d.NotifiedAt,
	}
}

func (s *Store) ensurePlanRequestIndexes(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.planRequests, "plan request", []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "organization_id", Value: 1}},
			Options: options.Index().SetUnique(true).
				SetPartialFilterExpression(bson.M{"status": string(PlanRequestNew)}).
				SetName("organization_id_1"),
		},
	})
}

func (s *Store) CreatePlanRequest(ctx context.Context, req *PlanRequest, telegramRecipients []int64) error {
	id, err := storage.ObjectID(req.ID)
	if err != nil {
		return err
	}
	orgID, err := storage.ObjectID(req.OrganizationID)
	if err != nil {
		return err
	}
	userID, err := storage.ObjectID(req.Requester.ID)
	if err != nil {
		return err
	}

	_, err = s.planRequests.InsertOne(ctx, planRequestDoc{
		ID:               id,
		OrganizationID:   orgID,
		OrganizationName: req.OrganizationName,
		TeamSize:         req.TeamSize,
		UserID:           userID,
		UserName:         req.Requester.Name,
		UserEmail:        req.Requester.Email,
		UserContact:      req.Requester.Contact,
		Status:           string(req.Status),
		CreatedAt:        req.CreatedAt,
		TelegramNotice:   newPlanRequestNotice(telegramRecipients, req.CreatedAt),
	})
	if storage.IsDuplicate(err) {
		return storage.ErrDuplicate
	}
	if err != nil {
		return fmt.Errorf("billing: create plan request: %w", err)
	}
	return nil
}

func (s *Store) OpenPlanRequest(ctx context.Context, orgID string) (*PlanRequest, error) {
	parsed, err := storage.ObjectID(orgID)
	if err != nil {
		return nil, err
	}

	var d planRequestDoc
	err = s.planRequests.FindOne(ctx, bson.M{
		"organization_id": parsed,
		"status":          string(PlanRequestNew),
	}).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "open plan request")
	}
	return d.toModel(), nil
}

func (s *Store) ListUnnotifiedPlanRequests(ctx context.Context, limit int) ([]PlanRequest, error) {
	return s.planRequestsBy(ctx, bson.M{
		"status":      string(PlanRequestNew),
		"notified_at": bson.M{"$exists": false},
	}, limit)
}

func (s *Store) MarkPlanRequestNotified(ctx context.Context, id string, at time.Time) error {
	parsed, err := storage.ObjectID(id)
	if err != nil {
		return err
	}

	_, err = s.planRequests.UpdateOne(ctx,
		bson.M{"_id": parsed},
		bson.M{"$set": bson.M{"notified_at": at}})
	if err != nil {
		return fmt.Errorf("billing: mark plan request notified: %w", err)
	}
	return nil
}

func (s *Store) ListOpenPlanRequests(ctx context.Context, limit int) ([]PlanRequest, error) {
	return s.planRequestsBy(ctx, bson.M{"status": string(PlanRequestNew)}, limit)
}

func (s *Store) planRequestsBy(ctx context.Context, filter bson.M, limit int) ([]PlanRequest, error) {
	cur, err := s.planRequests.Find(ctx, filter,
		options.Find().
			SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}).
			SetLimit(int64(limit)))
	if err != nil {
		return nil, fmt.Errorf("billing: list plan requests: %w", err)
	}

	var docs []planRequestDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("billing: decode plan requests: %w", err)
	}

	requests := make([]PlanRequest, 0, len(docs))
	for _, d := range docs {
		requests = append(requests, *d.toModel())
	}
	return requests, nil
}
