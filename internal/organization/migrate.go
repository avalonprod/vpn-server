package organization

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Backfill дозаполняет организации, созданные до интеграции с панелью. Без
// этого они не попадают ни в сверку (не совпадают с фильтром `dirty: true`),
// ни в проверку мест (нет `status` и `seats_limit`) — и то и другое молча,
// без единой ошибки в логе.
//
// Идемпотентна: документы с уже проставленными полями не трогает.
func (s *Store) Backfill(ctx context.Context, now time.Time) (int, error) {
	cur, err := s.col.Find(ctx, bson.M{
		"$or": []bson.M{
			{"status": bson.M{"$exists": false}},
			{"slug": bson.M{"$exists": false}},
			{"seats_limit": bson.M{"$exists": false}},
			{"dirty": bson.M{"$exists": false}},
			{"locations": bson.M{"$exists": false}},
			{"seats_used": bson.M{"$exists": false}},
		},
	})
	if err != nil {
		return 0, fmt.Errorf("organization: backfill scan: %w", err)
	}

	var docs []doc
	if err := cur.All(ctx, &docs); err != nil {
		return 0, fmt.Errorf("organization: backfill scan: %w", err)
	}
	if len(docs) == 0 {
		return 0, nil
	}

	for i := range docs {
		set := bson.M{"updated_at": now}

		if docs[i].Status == "" {
			set["status"] = string(StatusActive)
		}
		if docs[i].Locations == nil {
			set["locations"] = []string{}
		}
		// seats_used обязателен: TakeSeat сравнивает его с лимитом внутри $expr,
		// а отсутствующее поле сравнивается по правилам BSON, а не как ноль.
		// Полагаться на это нельзя — проставляем явно.
		if !docs[i].hasSeatsUsedField() {
			set["seats_used"] = 0
		}
		if docs[i].SeatsLimit == 0 {
			// Единственное осмысленное число, известное про старую организацию, —
			// заявленный при регистрации размер команды.
			limit := docs[i].TeamSize
			if limit <= 0 {
				limit = 1
			}
			set["seats_limit"] = limit
		}
		if docs[i].Slug == "" {
			slug, err := s.UniqueSlug(ctx, docs[i].Name)
			if err != nil {
				return 0, err
			}
			set["slug"] = slug
		}

		// Ставим в очередь на сверку: у такой организации ещё нет сквада.
		set["dirty"] = true
		set["dirty_at"] = now

		if _, err := s.col.UpdateByID(ctx, docs[i].ID, bson.M{"$set": set}); err != nil {
			return 0, fmt.Errorf("organization: backfill: %w", err)
		}
	}

	slog.Info("organizations backfilled for vpn integration", "count", len(docs))
	return len(docs), nil
}
