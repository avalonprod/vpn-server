package service

import (
	"context"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

type LocationService struct {
	store *store.Store
	cfg   Config
}

func (s *LocationService) List(ctx context.Context) ([]model.ServerLocation, error) {
	locations, err := s.store.Locations.List(ctx)
	if err != nil {
		return nil, err
	}

	for i := range locations {
		locations[i].Currency = s.currency(locations[i].Currency)
	}
	return locations, nil
}

func (s *LocationService) currency(value string) string {
	if currency := normalizeCurrency(value); currency != "" {
		return currency
	}
	return s.cfg.DefaultCurrency
}
