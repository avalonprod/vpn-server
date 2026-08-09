package usage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

const (
	defaultInterval  = 10 * time.Minute
	defaultRetention = 2 * 365 * 24 * time.Hour
	batchSize        = 500
)

type Config struct {
	Interval time.Duration
}

type Store struct {
	db        *mongo.Database
	samples   *mongo.Collection
	retention time.Duration
}

func NewStore(db *mongo.Database, retention time.Duration) *Store {
	if retention <= 0 {
		retention = defaultRetention
	}
	return &Store{
		db:        db,
		samples:   db.Collection("usage_samples"),
		retention: retention,
	}
}

func (s *Store) EnsureIndexes(ctx context.Context) error {
	specs, err := s.db.ListCollectionSpecifications(ctx, bson.M{"name": "usage_samples"})
	if err != nil {
		return fmt.Errorf("usage: list collections: %w", err)
	}

	seconds := int64(s.retention.Seconds())

	if len(specs) == 0 {
		opts := options.CreateCollection().
			SetTimeSeriesOptions(options.TimeSeries().
				SetTimeField("taken_at").
				SetMetaField("member_id").
				SetGranularity("minutes")).
			SetExpireAfterSeconds(seconds)

		if err := s.db.CreateCollection(ctx, "usage_samples", opts); err != nil {
			return fmt.Errorf("usage: create time series: %w", err)
		}
		return nil
	}

	if specs[0].Type != "timeseries" {
		slog.Error("usage_samples is not a time series collection, "+
			"drop the database and start again or samples will not expire",
			"type", specs[0].Type)
		return nil
	}
	return s.applyRetention(ctx, seconds)
}

func (s *Store) applyRetention(ctx context.Context, seconds int64) error {
	err := s.db.RunCommand(ctx, bson.D{
		{Key: "collMod", Value: "usage_samples"},
		{Key: "expireAfterSeconds", Value: seconds},
	}).Err()
	if err != nil {
		return fmt.Errorf("usage: set sample ttl: %w", err)
	}
	return nil
}

type sample struct {
	TakenAt      time.Time     `bson:"taken_at"`
	MemberID     bson.ObjectID `bson:"member_id"`
	CounterBytes int64         `bson:"counter_bytes"`
	DeltaBytes   int64         `bson:"delta_bytes"`
}

func (s *Store) InsertSample(ctx context.Context, memberID string, counter, delta int64, now time.Time) error {
	parsed, err := storage.ObjectID(memberID)
	if err != nil {
		return err
	}

	if _, err := s.samples.InsertOne(ctx, sample{
		TakenAt:      now,
		MemberID:     parsed,
		CounterBytes: counter,
		DeltaBytes:   delta,
	}); err != nil {
		return fmt.Errorf("usage: insert sample: %w", err)
	}
	return nil
}

type Collector struct {
	members  *user.Store
	store    *Store
	provider vpn.Provider
	cfg      Config
}

func NewCollector(members *user.Store, store *Store, provider vpn.Provider, cfg Config) *Collector {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	return &Collector{members: members, store: store, provider: provider, cfg: cfg}
}

func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(c.cfg.Interval)
	defer ticker.Stop()

	slog.Info("usage collector started", "interval", c.cfg.Interval)

	for {
		select {
		case <-ctx.Done():
			slog.Info("usage collector stopped")
			return
		case <-ticker.C:
			if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
				slog.Error("usage collection failed", "error", err)
			}
		}
	}
}

func (c *Collector) RunOnce(ctx context.Context) error {
	members, err := c.members.ListForUsage(ctx, batchSize)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for i := range members {
		err := c.collect(ctx, &members[i], now)
		if err == nil {
			continue
		}
		if errors.Is(err, vpn.ErrUnavailable) {
			return err
		}

		slog.Error("collect usage failed", "member_id", members[i].ID, "error", err)
		if err := c.members.TouchSampled(ctx, members[i].ID, now); err != nil {
			slog.Error("touch sampled failed", "member_id", members[i].ID, "error", err)
		}
	}
	return nil
}

func (c *Collector) collect(ctx context.Context, m *user.User, now time.Time) error {
	usage, err := c.provider.GetUsage(ctx, m.RemnawaveUUID, m.RemnawaveShortUUID)
	if errors.Is(err, vpn.ErrNotFound) {
		return c.members.MarkDirty(ctx, m.ID, now)
	}
	if err != nil {
		return err
	}

	delta := Delta(usage.CounterBytes, m.LastCounterBytes)

	if err := c.store.InsertSample(ctx, m.ID, usage.CounterBytes, delta, now); err != nil {
		return err
	}
	return c.members.SetUsageCursor(ctx, m.ID, usage.CounterBytes, now)
}

func Delta(current, previous int64) int64 {
	if current < previous {
		return current
	}
	return current - previous
}
