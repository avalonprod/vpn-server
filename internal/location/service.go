package location

import (
	"context"
	"strings"
)

type Service struct {
	store           *Store
	defaultCurrency string
}

func NewService(store *Store, defaultCurrency string) *Service {
	if defaultCurrency == "" {
		defaultCurrency = "USD"
	}
	return &Service{store: store, defaultCurrency: defaultCurrency}
}

func (s *Service) List(ctx context.Context) ([]Location, error) {
	locations, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}

	for i := range locations {
		locations[i].Currency = s.currency(locations[i].Currency)
	}
	return locations, nil
}

func (s *Service) currency(value string) string {
	if currency := strings.ToUpper(strings.TrimSpace(value)); currency != "" {
		return currency
	}
	return s.defaultCurrency
}
