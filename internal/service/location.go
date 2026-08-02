package service

import (
	"context"
	"strings"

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

type selectedServers struct {
	Servers  []model.SelectedServer
	Total    float64
	Currency string
}

const maxSelectedServers = 50

func (s *AuthService) selectServers(ctx context.Context, codes []string) (*selectedServers, error) {
	if len(codes) == 0 {
		return nil, invalid("server_codes must contain at least one server")
	}
	if len(codes) > maxSelectedServers {
		return nil, invalid("server_codes must contain at most %d servers", maxSelectedServers)
	}

	wanted := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))

	for _, raw := range codes {
		code := strings.ToLower(strings.TrimSpace(raw))
		if code == "" {
			return nil, invalid("server_codes must not contain empty values")
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		wanted = append(wanted, code)
	}

	found, err := s.store.Locations.ListByCodes(ctx, wanted)
	if err != nil {
		return nil, err
	}

	byCode := make(map[string]model.ServerLocation, len(found))
	for _, location := range found {
		byCode[location.Code] = location
	}

	result := &selectedServers{Servers: make([]model.SelectedServer, 0, len(wanted))}
	for _, code := range wanted {
		location, ok := byCode[code]
		if !ok {
			return nil, invalid("unknown server code: %s", code)
		}

		currency := normalizeCurrency(location.Currency)
		if currency == "" {
			currency = s.cfg.DefaultCurrency
		}
		if result.Currency == "" {
			result.Currency = currency
		} else if result.Currency != currency {
			return nil, invalid("selected servers have different currencies: %s and %s", result.Currency, currency)
		}

		result.Servers = append(result.Servers, model.SelectedServer{
			Code:     location.Code,
			Name:     location.Name,
			City:     location.City,
			Country:  location.Country,
			Price:    location.PricePerMonth,
			Currency: currency,
		})
		result.Total += location.PricePerMonth
	}

	return result, nil
}
