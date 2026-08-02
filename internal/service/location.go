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
	cfg   Config
}

// List возвращает локации из базы. Валюта приводится к верхнему регистру,
// а у локаций без неё подставляется валюта по умолчанию — чтобы лендингу
// не приходилось разбираться с пустыми и разнорегистровыми значениями.
func (s *LocationService) List(ctx context.Context) ([]model.ServerLocation, error) {
	locations, err := s.store.Locations.List(ctx)
	if err != nil {
		return nil, err
	}

	for i := range locations {
		currency := normalizeCurrency(locations[i].Currency)
		if currency == "" {
			currency = s.cfg.DefaultCurrency
		}
		locations[i].Currency = currency
	}
	return locations, nil
}
