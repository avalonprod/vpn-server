package user

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

type IntegrationStatus struct {
	Enabled   bool   `json:"enabled"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`

	SquadReady   bool     `json:"squad_ready"`
	SyncError    string   `json:"sync_error,omitempty"`
	Locations    []string `json:"locations"`
	AllLocations bool     `json:"all_locations"`
	InboundTags  []string `json:"inbound_tags"`

	Members            int64 `json:"members"`
	MembersProvisioned int64 `json:"members_provisioned"`
	MembersPending     int64 `json:"members_pending"`

	Hint string `json:"hint,omitempty"`
}

func (s *Service) IntegrationStatus(ctx context.Context, orgID string) (IntegrationStatus, error) {
	org, err := s.organizations.GetByID(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, notFoundOr(err)
	}

	status := IntegrationStatus{
		Enabled:      s.provider != nil,
		Locations:    org.Locations,
		AllLocations: len(org.Locations) == 0,
		SquadReady:   org.SquadUUID != "",
		SyncError:    org.SyncError,
		InboundTags:  []string{},
	}

	total, provisioned, err := s.store.CountProvisioned(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, err
	}
	status.Members = total
	status.MembersProvisioned = provisioned
	status.MembersPending = total - provisioned

	if status.Enabled {
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		inbounds, err := s.provider.ListInbounds(checkCtx)
		if err != nil {
			status.Error = err.Error()
		} else {
			status.Reachable = true

			if status.AllLocations {
				for _, inbound := range inbounds {
					if inbound.Tag != "" {
						status.InboundTags = append(status.InboundTags, inbound.Tag)
					}
				}
			}
		}
	}

	if !status.AllLocations && s.locations != nil {
		locs, err := s.locations.ListByCodes(ctx, org.Locations)
		if err != nil {
			return IntegrationStatus{}, err
		}
		seen := map[string]bool{}
		for _, loc := range locs {
			for _, tag := range loc.InboundTags {
				if tag != "" && !seen[tag] {
					seen[tag] = true
					status.InboundTags = append(status.InboundTags, tag)
				}
			}
		}
	}

	status.Hint = hintFor(status)
	return status, nil
}

func hintFor(s IntegrationStatus) string {
	switch {
	case !s.Enabled:
		return "интеграция выключена: задайте REMNAWAVE_URL и REMNAWAVE_TOKEN и перезапустите сервис"
	case !s.Reachable:
		return "панель не отвечает: проверьте адрес, токен и доступность по приватной сети"
	case s.SyncError != "":
		return "последняя сверка не удалась: " + s.SyncError
	case s.AllLocations && len(s.InboundTags) == 0:
		return "в панели нет ни одного инбаунда: заведите их в профилях конфигурации Remnawave"
	case len(s.InboundTags) == 0:
		return "у выбранных локаций нет тегов инбаундов: сверьтесь с GET /api/v1/vpn/inbounds"
	case !s.SquadReady:
		return "сквад ещё не создан: сверка сделает это в течение SYNC_INTERVAL"
	case s.MembersPending > 0:
		return "часть сотрудников ещё не заведена в панели, сверка их подхватит"
	default:
		return ""
	}
}

func (s *Service) Inbounds(ctx context.Context) ([]vpn.Inbound, error) {
	if s.provider == nil {
		return nil, apperr.ErrIntegrationDisabled
	}

	inbounds, err := s.provider.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}

	usedBy := map[string][]string{}
	if s.locations != nil {
		all, err := s.locations.ListAll(ctx)
		if err != nil {
			return nil, err
		}
		for _, loc := range all {
			for _, tag := range loc.Tags {
				usedBy[tag] = append(usedBy[tag], loc.Code)
			}
		}
	}

	for i := range inbounds {
		if codes, ok := usedBy[inbounds[i].Tag]; ok {
			inbounds[i].UsedBy = codes
		}
	}
	return inbounds, nil
}

func (s *Service) SetOrganizationLocations(ctx context.Context, orgID string, codes []string) (*organization.Organization, error) {
	if s.locations == nil {
		return nil, apperr.ErrIntegrationDisabled
	}

	normalized, err := s.locations.ValidateCodes(ctx, codes)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if err := s.organizations.SetLocations(ctx, orgID, normalized, now); err != nil {
		return nil, notFoundOr(err)
	}

	if err := s.store.MarkOrganizationDirty(ctx, orgID, now); err != nil {
		return nil, err
	}

	org, err := s.organizations.GetByID(ctx, orgID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return org, nil
}

func (s *Service) UpsertLocation(ctx context.Context, req location.UpsertReq) (*location.AdminView, error) {
	if s.locations == nil {
		return nil, apperr.ErrIntegrationDisabled
	}

	if s.provider != nil {
		inbounds, err := s.provider.ListInbounds(ctx)
		if err == nil {
			known := map[string]bool{}
			for _, inbound := range inbounds {
				known[inbound.Tag] = true
			}

			var unknown []string
			for _, tag := range req.InboundTags {
				if !known[tag] {
					unknown = append(unknown, tag)
				}
			}
			if len(unknown) > 0 {
				return nil, apperr.Invalid("panel has no inbounds with tags: %s", strings.Join(unknown, ", "))
			}
		}
	}

	return s.locations.Upsert(ctx, req, time.Now().UTC())
}

func (s *Service) ListLocations(ctx context.Context) ([]location.AdminView, error) {
	if s.locations == nil {
		return nil, apperr.ErrIntegrationDisabled
	}
	return s.locations.ListAll(ctx)
}

func (s *Service) DeleteLocation(ctx context.Context, code string) error {
	if s.locations == nil {
		return apperr.ErrIntegrationDisabled
	}

	if err := s.locations.Delete(ctx, code); err != nil {
		return notFoundOr(err)
	}

	orgs, err := s.organizations.ListActive(ctx)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for i := range orgs {
		if !slices.Contains(orgs[i].Locations, code) {
			continue
		}

		remaining := make([]string, 0, len(orgs[i].Locations))
		for _, existing := range orgs[i].Locations {
			if existing != code {
				remaining = append(remaining, existing)
			}
		}
		if err := s.organizations.SetLocations(ctx, orgs[i].ID, remaining, now); err != nil {
			return err
		}
		if err := s.store.MarkOrganizationDirty(ctx, orgs[i].ID, now); err != nil {
			return err
		}
	}
	return nil
}
