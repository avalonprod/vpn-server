package billing

import (
	"context"
	"time"

	"github.com/spaceszone/vpn-server/internal/storage"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type planRequestNoticeDoc struct {
	Pending    bool      `bson:"pending"`
	Recipients []int64   `bson:"recipients"`
	Delivered  []int64   `bson:"delivered"`
	NextAt     time.Time `bson:"next_at"`
	Lease      string    `bson:"lease"`
	Attempts   int       `bson:"attempts"`
}

type PlanRequestNotice struct {
	Request    PlanRequest
	Recipients []int64
	Delivered  []int64
	Lease      string
	Attempts   int
}

func newPlanRequestNotice(recipients []int64, now time.Time) *planRequestNoticeDoc {
	if len(recipients) == 0 {
		return nil
	}
	return &planRequestNoticeDoc{
		Pending:    true,
		Recipients: append([]int64(nil), recipients...),
		Delivered:  []int64{},
		NextAt:     now,
	}
}

func (s *Store) EnsurePlanRequestNoticeIndex(ctx context.Context) error {
	return storage.EnsureIndexes(ctx, s.planRequests, "plan request Telegram notice", []mongo.IndexModel{{
		Keys:    bson.D{{Key: "telegram_notice.next_at", Value: 1}},
		Options: options.Index().SetPartialFilterExpression(bson.M{"telegram_notice.pending": true}),
	}})
}

func (s *Store) ClaimPlanRequestNotice(ctx context.Context, now time.Time) (*PlanRequestNotice, error) {
	lease := storage.NewID()
	var d planRequestDoc
	err := s.planRequests.FindOneAndUpdate(ctx,
		bson.M{"telegram_notice.pending": true, "telegram_notice.next_at": bson.M{"$lte": now}},
		bson.M{
			"$set": bson.M{"telegram_notice.next_at": now.Add(time.Minute), "telegram_notice.lease": lease},
			"$inc": bson.M{"telegram_notice.attempts": 1},
		},
		options.FindOneAndUpdate().
			SetSort(bson.D{{Key: "telegram_notice.next_at", Value: 1}}).
			SetReturnDocument(options.After),
	).Decode(&d)
	if err != nil {
		return nil, storage.Decoded(err, "claim plan request Telegram notice")
	}
	return &PlanRequestNotice{
		Request:    *d.toModel(),
		Recipients: d.TelegramNotice.Recipients,
		Delivered:  d.TelegramNotice.Delivered,
		Lease:      lease,
		Attempts:   d.TelegramNotice.Attempts,
	}, nil
}

func (s *Store) UpdatePlanRequestNotice(ctx context.Context, n *PlanRequestNotice, delivered []int64, pending bool, next time.Time, failure string) error {
	id, err := storage.ObjectID(n.Request.ID)
	if err != nil {
		return err
	}
	res, err := s.planRequests.UpdateOne(ctx,
		bson.M{"_id": id, "telegram_notice.lease": n.Lease},
		bson.M{"$set": bson.M{
			"telegram_notice.delivered":  delivered,
			"telegram_notice.pending":    pending,
			"telegram_notice.next_at":    next,
			"telegram_notice.last_error": failure,
		}},
	)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return storage.ErrNotFound
	}
	return nil
}
