package activity

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
)

const (
	defaultPerPage = 20
	maxPerPage     = 100
	maxQueryLength = 200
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

func (s *Service) List(ctx context.Context, params ListParams) (Page, error) {
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PerPage < 1 {
		params.PerPage = defaultPerPage
	}
	if params.PerPage > maxPerPage {
		params.PerPage = maxPerPage
	}

	params.Query = strings.TrimSpace(params.Query)
	if len(params.Query) > maxQueryLength {
		return Page{}, apperr.Invalid("q must be at most %d characters", maxQueryLength)
	}
	if params.Type != "" && !params.Type.Valid() {
		return Page{}, apperr.Invalid("type must be one of: create, update, delete")
	}

	entries, total, err := s.store.List(ctx, params)
	if err != nil {
		return Page{}, err
	}

	totalPages := int((total + int64(params.PerPage) - 1) / int64(params.PerPage))

	return Page{
		Items:      entries,
		Page:       params.Page,
		PerPage:    params.PerPage,
		Total:      total,
		TotalPages: totalPages,
	}, nil
}
