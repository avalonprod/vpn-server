package service

import (
	"context"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

// LocationService — каталог локаций для лендинга и выбора при регистрации.
// Каталог полностью ведётся в базе, приложение его не наполняет.
type LocationService struct {
	store *store.Store
}

// List возвращает локации из базы.
func (s *LocationService) List(ctx context.Context) ([]model.ServerLocation, error) {
	return s.store.Locations.List(ctx)
}
