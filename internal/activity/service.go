package activity

import (
	"context"
	"log/slog"
	"time"
)

type Service struct {
	store *Store
}

func NewService(store *Store) *Service {
	return &Service{store: store}
}

func (s *Service) Record(ctx context.Context, entry Entry) {
	entry.CreatedAt = time.Now().UTC()

	if err := s.store.Create(ctx, entry); err != nil {
		slog.Error("activity log failed",
			"action", entry.Action,
			"actor_id", entry.Actor.ID,
			"error", err)
	}
}
