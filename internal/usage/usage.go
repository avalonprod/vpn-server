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

	"github.com/spaceszone/vpn-server/internal/member"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

const (
	defaultInterval  = 10 * time.Minute
	defaultRetention = 2 * 365 * 24 * time.Hour
	batchSize        = 500
)

type Config struct {
	Interval  time.Duration
	Retention time.Duration
}

// Store хранит отсчёты трафика. Сырые значения лежат в time series коллекции:
// MongoDB сама группирует их по времени, сжимает и удаляет по сроку.
type Store struct {
	db        *mongo.Database
	samples   *mongo.Collection
	daily     *mongo.Collection
	retention time.Duration
}

func NewStore(db *mongo.Database, retention time.Duration) *Store {
	if retention <= 0 {
		retention = defaultRetention
	}
	return &Store{
		db:        db,
		samples:   db.Collection("usage_samples"),
		daily:     db.Collection("usage_daily"),
		retention: retention,
	}
}

// EnsureIndexes создаёт time series коллекцию. Обычным CreateIndex такую
// коллекцию не сделать — тип задаётся только при создании.
func (s *Store) EnsureIndexes(ctx context.Context) error {
	names, err := s.db.ListCollectionNames(ctx, bson.M{"name": "usage_samples"})
	if err != nil {
		return fmt.Errorf("usage: list collections: %w", err)
	}

	if len(names) == 0 {
		opts := options.CreateCollection().
			SetTimeSeriesOptions(options.TimeSeries().
				SetTimeField("taken_at").
				SetMetaField("member_id").
				SetGranularity("minutes")).
			SetExpireAfterSeconds(int64(s.retention.Seconds()))

		if err := s.db.CreateCollection(ctx, "usage_samples", opts); err != nil {
			return fmt.Errorf("usage: create time series: %w", err)
		}
	}

	return storage.EnsureIndexes(ctx, s.daily, "usage daily", []mongo.IndexModel{
		{
			Keys: bson.D{
				{Key: "member_id", Value: 1},
				{Key: "day", Value: -1},
			},
			Options: options.Index().SetUnique(true),
		},
		{Keys: bson.D{{Key: "org_id", Value: 1}, {Key: "day", Value: -1}}},
	})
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

// Total — потребление сотрудника за период. Считается по дельтам, а не по
// сырому счётчику: тот сбрасывается панелью и истории не хранит.
func (s *Store) Total(ctx context.Context, memberID string, from, to time.Time) (int64, error) {
	parsed, err := storage.ObjectID(memberID)
	if err != nil {
		return 0, err
	}

	cur, err := s.samples.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{
			"member_id": parsed,
			"taken_at":  bson.M{"$gte": from, "$lt": to},
		}}},
		{{Key: "$group", Value: bson.M{
			"_id":   nil,
			"total": bson.M{"$sum": "$delta_bytes"},
		}}},
	})
	if err != nil {
		return 0, fmt.Errorf("usage: total: %w", err)
	}

	var rows []struct {
		Total int64 `bson:"total"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return 0, fmt.Errorf("usage: total: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return rows[0].Total, nil
}

// Rollup сворачивает сырые отсчёты в дневные итоги. Без него сто сотрудников
// при опросе раз в десять минут дают около полутора миллионов документов в год,
// и отчёты начинают читать всю историю.
func (s *Store) Rollup(ctx context.Context, day time.Time, memberOrg map[string]string) error {
	from := day.UTC().Truncate(24 * time.Hour)
	to := from.Add(24 * time.Hour)

	cur, err := s.samples.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"taken_at": bson.M{"$gte": from, "$lt": to}}}},
		{{Key: "$group", Value: bson.M{
			"_id":   "$member_id",
			"total": bson.M{"$sum": "$delta_bytes"},
		}}},
	})
	if err != nil {
		return fmt.Errorf("usage: rollup: %w", err)
	}

	var rows []struct {
		MemberID bson.ObjectID `bson:"_id"`
		Total    int64         `bson:"total"`
	}
	if err := cur.All(ctx, &rows); err != nil {
		return fmt.Errorf("usage: rollup: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}

	models := make([]mongo.WriteModel, 0, len(rows))
	for _, row := range rows {
		update := bson.M{"bytes": row.Total}
		if orgID, ok := memberOrg[row.MemberID.Hex()]; ok {
			if parsed, err := storage.ObjectID(orgID); err == nil {
				update["org_id"] = parsed
			}
		}

		models = append(models, mongo.NewUpdateOneModel().
			SetFilter(bson.M{"member_id": row.MemberID, "day": from}).
			SetUpdate(bson.M{"$set": update}).
			SetUpsert(true))
	}

	if _, err := s.daily.BulkWrite(ctx, models); err != nil {
		return fmt.Errorf("usage: rollup write: %w", err)
	}
	return nil
}

// Collector опрашивает счётчики трафика. Отдельный воркер от сверки: у него
// свой ритм и своя устойчивость к отказам панели.
type Collector struct {
	members  *member.Store
	store    *Store
	provider vpn.Provider
	cfg      Config
}

func NewCollector(members *member.Store, store *Store, provider vpn.Provider, cfg Config) *Collector {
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
		if err := c.collect(ctx, &members[i], now); err != nil {
			if errors.Is(err, vpn.ErrUnavailable) {
				// Панель недоступна — следующий цикл доберёт. Дельта не
				// потеряется: она считается от сохранённого курсора.
				return err
			}
			slog.Error("collect usage failed", "member_id", members[i].ID, "error", err)
		}
	}
	return nil
}

func (c *Collector) collect(ctx context.Context, m *member.Member, now time.Time) error {
	usage, err := c.provider.GetUsage(ctx, m.RemnawaveUUID)
	if errors.Is(err, vpn.ErrNotFound) {
		// Пользователя в панели нет: пометим к сверке, она восстановит.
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

// Delta считает прирост с прошлого замера. Ветка с уменьшением обязательна:
// панель сбрасывает счётчик по своей стратегии, и без неё сброс дал бы
// отрицательную дельту и испорченный расчёт.
func Delta(current, previous int64) int64 {
	if current < previous {
		return current
	}
	return current - previous
}
