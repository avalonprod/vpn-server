package organization

import (
	"context"
	"time"

	"github.com/spaceszone/vpn-server/internal/storage"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type leadNoticeDoc struct {
	Pending    bool      `bson:"pending"`
	Recipients []int64   `bson:"recipients"`
	Delivered  []int64   `bson:"delivered"`
	NextAt     time.Time `bson:"next_at"`
	Lease      string    `bson:"lease"`
	Attempts   int       `bson:"attempts"`
}

type LeadNotice struct {
	OrganizationID string
	Recipients     []int64
	Delivered      []int64
	Lease          string
	Attempts       int
}

func newLeadNotice(recipients []int64, now time.Time) *leadNoticeDoc {
	if len(recipients) == 0 {
		return nil
	}
	return &leadNoticeDoc{Pending: true, Recipients: recipients, Delivered: []int64{}, NextAt: now.Add(15 * time.Second)}
}

func (s *Store) EnsureLeadNoticeIndex(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.col, "lead notice", []mongo.IndexModel{{
		Keys:    bson.D{{Key: "lead_notice.next_at", Value: 1}},
		Options: options.Index().SetPartialFilterExpression(bson.M{"lead_notice.pending": true}),
	}})
}

func (s *Store) ClaimLeadNotice(ctx context.Context, now time.Time) (*LeadNotice, error) {
	lease := storage.NewID()
	var d doc
	err := s.col.FindOneAndUpdate(ctx, bson.M{"lead_notice.pending": true, "lead_notice.next_at": bson.M{"$lte": now}},
		bson.M{"$set": bson.M{"lead_notice.next_at": now.Add(time.Minute), "lead_notice.lease": lease}, "$inc": bson.M{"lead_notice.attempts": 1}},
		options.FindOneAndUpdate().SetSort(bson.D{{Key: "lead_notice.next_at", Value: 1}}).SetReturnDocument(options.After)).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "claim lead notice")
	}
	return &LeadNotice{OrganizationID: d.ID.Hex(), Recipients: d.LeadNotice.Recipients, Delivered: d.LeadNotice.Delivered, Lease: lease, Attempts: d.LeadNotice.Attempts}, nil
}

func (s *Store) UpdateLeadNotice(ctx context.Context, n *LeadNotice, delivered []int64, pending bool, next time.Time, failure string) error {
	id, err := storage.ObjectID(n.OrganizationID)
	if err != nil {
		return err
	}
	res, err := s.col.UpdateOne(ctx, bson.M{"_id": id, "lead_notice.lease": n.Lease}, bson.M{"$set": bson.M{
		"lead_notice.delivered": delivered, "lead_notice.pending": pending, "lead_notice.next_at": next, "lead_notice.last_error": failure,
	}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}
