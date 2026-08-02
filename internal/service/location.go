package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

// LocationService — каталог локаций для выбора при регистрации.
type LocationService struct {
	store *store.Store
}

// List возвращает активные локации из базы.
func (s *LocationService) List(ctx context.Context) ([]model.ServerLocation, error) {
	return s.store.Locations.List(ctx)
}

// EnsureDefaults наполняет каталог стартовым набором, если он пуст.
// Вызывается при старте приложения.
func (s *LocationService) EnsureDefaults(ctx context.Context) error {
	count, err := s.store.Locations.Count(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	now := time.Now().UTC()
	defaults := model.DefaultServerLocations()
	for i := range defaults {
		defaults[i].CreatedAt = now
		defaults[i].UpdatedAt = now
	}

	inserted, err := s.store.Locations.CreateMany(ctx, defaults)
	if err != nil {
		return err
	}
	if inserted > 0 {
		slog.Info("locations catalog seeded", "count", inserted)
	}
	return nil
}
