package user

import (
	"context"
	"time"
)

type IntegrationStatus struct {
	Enabled   bool   `json:"enabled"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`

	Squad       string   `json:"squad"`
	SquadReady  bool     `json:"squad_ready"`
	InboundTags []string `json:"inbound_tags"`

	Members            int64 `json:"members"`
	MembersProvisioned int64 `json:"members_provisioned"`
	MembersPending     int64 `json:"members_pending"`
	MembersFailed      int64 `json:"members_failed"`
	WelcomePending     int64 `json:"welcome_pending"`

	EntitlementSynced bool       `json:"entitlement_synced"`
	AccessActive      bool       `json:"access_active"`
	AccessUntil       *time.Time `json:"access_until,omitempty"`

	SyncError string `json:"sync_error,omitempty"`

	Hint string `json:"hint,omitempty"`
}

func (s *Service) IntegrationStatus(ctx context.Context, orgID string) (IntegrationStatus, error) {
	org, err := s.organizations.GetByID(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, notFoundOr(err)
	}

	status := IntegrationStatus{
		Enabled:      s.provider != nil,
		Squad:        s.cfg.Squad,
		InboundTags:  []string{},
		AccessActive: org.Active(time.Now().UTC()),
		AccessUntil:  org.ExpiresAt,
	}

	total, provisioned, err := s.store.CountProvisioned(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, err
	}
	status.Members = total
	status.MembersProvisioned = provisioned
	status.MembersPending = total - provisioned

	failed, reason, err := s.store.SyncFailures(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, err
	}
	status.MembersFailed = failed
	status.SyncError = reason

	awaiting, err := s.store.CountAwaitingWelcome(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, err
	}
	status.WelcomePending = awaiting

	synced, err := s.organizations.EntitlementSynced(ctx, orgID)
	if err != nil {
		return IntegrationStatus{}, err
	}
	status.EntitlementSynced = synced

	if status.Enabled {
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		inbounds, err := s.provider.ListInbounds(checkCtx)
		if err != nil {
			status.Error = err.Error()
		} else {
			status.Reachable = true
			for _, inbound := range inbounds {
				if inbound.Tag != "" {
					status.InboundTags = append(status.InboundTags, inbound.Tag)
				}
			}
		}

		if status.Reachable {
			if _, err := s.provider.ResolveSquad(checkCtx, s.cfg.Squad); err != nil {
				status.Error = err.Error()
			} else {
				status.SquadReady = true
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
	case !s.SquadReady:
		return "сквад из REMNAWAVE_SQUAD не найден в панели: " + s.Error
	case len(s.InboundTags) == 0:
		return "в панели нет ни одного инбаунда: заведите их в профилях конфигурации Remnawave"
	case !s.AccessActive:
		return "доступ организации кончился: VPN выключен у всех до продления подписки"
	case s.MembersFailed > 0:
		return "сверка не может завести часть людей в панели: " + s.SyncError
	case !s.EntitlementSynced:
		return "права организации изменились и ещё не доехали до панели: сверка разошлёт их следующим проходом"
	case s.MembersPending > 0:
		return "часть сотрудников ещё не заведена в панели, сверка их подхватит"
	case s.WelcomePending > 0:
		return "доступ заведён, но письмо с конфигурацией ещё не ушло: смотрите в логе welcome"
	default:
		return ""
	}
}
