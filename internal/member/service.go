package member

import (
	"bytes"
	"context"
	"errors"
	"html"
	"log/slog"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/secret"
	"github.com/spaceszone/vpn-server/templates"
)

const (
	defaultPerPage    = 20
	maxPerPage        = 100
	maxQueryLength    = 200
	maxNameLength     = 200
	maxDeviceLimit    = 100
	defaultDevices    = 3
	emailSendTimeout  = 30 * time.Second
	defaultInviteTTL  = 24 * time.Hour
	subscriptionRoute = "/s/"
)

type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody string) error
}

type Config struct {
	InviteTTL time.Duration
	// FrontendURL — куда ведёт ссылка из письма: страница подключения.
	FrontendURL string
	// SubscriptionURL — публичный адрес выдачи подписки. Отдельный от
	// основного, чтобы можно было вынести на свой поддомен.
	SubscriptionURL string
	SupportEmail    string
}

type Service struct {
	store      *Store
	orgs       *organization.Store
	locations  *location.Store
	provider   vpn.Provider
	mailer     Mailer
	cfg        Config
	background *sync.WaitGroup
}

func NewService(store *Store, orgs *organization.Store, locations *location.Store,
	provider vpn.Provider, mailer Mailer, cfg Config) *Service {
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = defaultInviteTTL
	}

	return &Service{
		store:      store,
		orgs:       orgs,
		locations:  locations,
		provider:   provider,
		mailer:     mailer,
		cfg:        cfg,
		background: &sync.WaitGroup{},
	}
}

func (s *Service) WaitBackground() { s.background.Wait() }

// seatsRecountInterval — как часто счётчик мест сверяется с реальностью.
// Он расходится при сбоях между занятием места и вставкой сотрудника, и без
// пересчёта организация со временем упирается в лимит на пустом месте.
const seatsRecountInterval = time.Hour

// RunSeatsRecount держит счётчик мест в согласии с фактическим числом
// сотрудников. Первый проход делается сразу при старте: расхождение могло
// накопиться, пока сервис не работал.
func (s *Service) RunSeatsRecount(ctx context.Context) {
	ticker := time.NewTicker(seatsRecountInterval)
	defer ticker.Stop()

	for {
		if err := s.RecountSeats(ctx); err != nil && ctx.Err() == nil {
			slog.Error("seats recount failed", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Create заводит сотрудника и ставит его в очередь на сверку. Панель здесь не
// вызывается: её недоступность не должна мешать добавить человека.
func (s *Service) Create(ctx context.Context, orgID string, inp CreateReq) (*Member, error) {
	email, err := normalizeEmail(inp.Email)
	if err != nil {
		return nil, err
	}
	fullName, err := validateName(inp.FullName)
	if err != nil {
		return nil, err
	}
	deviceLimit, err := validateDeviceLimit(inp.DeviceLimit)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()

	// Место занимается до вставки: условие и инкремент выполняются над одним
	// документом атомарно. Проверка счётчиком с последующей вставкой пропустила
	// бы два параллельных запроса на границе лимита.
	org, err := s.orgs.TakeSeat(ctx, orgID, now)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrNoSeats
	}
	if err != nil {
		return nil, err
	}

	subToken, err := secret.Token()
	if err != nil {
		s.releaseSeat(ctx, orgID)
		return nil, err
	}

	m := &Member{
		ID:             storage.NewID(),
		OrganizationID: orgID,
		Email:          strings.TrimSpace(inp.Email),
		EmailLC:        email,
		FullName:       fullName,
		Status:         StatusInvited,
		DeviceLimit:    deviceLimit,
		SubToken:       subToken,
		SubTokenAt:     &now,
		Dirty:          true,
		DirtyAt:        &now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.Create(ctx, m); err != nil {
		// Место возвращается: иначе счётчик уедет при каждой неудачной вставке.
		s.releaseSeat(ctx, orgID)
		if errors.Is(err, storage.ErrDuplicate) {
			return nil, apperr.ErrEmailExists
		}
		return nil, err
	}

	if err := s.sendInvite(ctx, m, org); err != nil {
		slog.Error("member invite failed", "member_id", m.ID, "error", err)
	}
	return m, nil
}

func (s *Service) List(ctx context.Context, orgID string, params ListParams) (Page, error) {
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
	if params.Status != "" && !params.Status.Valid() {
		return Page{}, apperr.Invalid("status must be one of: invited, active, suspended, removed")
	}
	params.OrganizationID = orgID

	members, total, err := s.store.List(ctx, params)
	if err != nil {
		return Page{}, err
	}

	totalPages := int((total + int64(params.PerPage) - 1) / int64(params.PerPage))
	return Page{
		Items:      Responses(members),
		Page:       params.Page,
		PerPage:    params.PerPage,
		Total:      total,
		TotalPages: totalPages,
	}, nil
}

func (s *Service) Get(ctx context.Context, orgID, id string) (*Member, error) {
	m, err := s.store.GetByID(ctx, id)
	if err != nil {
		return nil, notFoundOr(err)
	}
	// Чужой сотрудник должен выглядеть несуществующим.
	if m.OrganizationID != orgID {
		return nil, apperr.ErrNotFound
	}
	return m, nil
}

func (s *Service) Update(ctx context.Context, orgID, id string, inp UpdateReq) (*Member, error) {
	m, err := s.Get(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if m.Status == StatusRemoved {
		return nil, apperr.Invalid("member is removed")
	}

	fields := map[string]any{}

	if inp.FullName != nil {
		fullName, err := validateName(*inp.FullName)
		if err != nil {
			return nil, err
		}
		fields["full_name"] = fullName
		m.FullName = fullName
	}
	if inp.DeviceLimit != nil {
		limit, err := validateDeviceLimit(*inp.DeviceLimit)
		if err != nil {
			return nil, err
		}
		fields["device_limit"] = limit
		m.DeviceLimit = limit
	}
	if inp.Status != nil {
		// Через эту ручку меняется только блокировка: перевод в active из
		// invited делает переход по приглашению, а removed — отдельный вызов.
		if *inp.Status != StatusActive && *inp.Status != StatusSuspended {
			return nil, apperr.Invalid("status must be active or suspended")
		}
		fields["status"] = string(*inp.Status)
		m.Status = *inp.Status
	}

	if len(fields) == 0 {
		return m, nil
	}

	now := time.Now().UTC()
	if err := s.store.Update(ctx, id, fields, now); err != nil {
		return nil, notFoundOr(err)
	}
	m.UpdatedAt = now
	return m, nil
}

// Remove — увольнение: пользователь удаляется из панели сверкой, место
// освобождается сразу.
func (s *Service) Remove(ctx context.Context, orgID, id string) error {
	m, err := s.Get(ctx, orgID, id)
	if err != nil {
		return err
	}
	if m.Status == StatusRemoved {
		return nil
	}

	now := time.Now().UTC()
	if err := s.store.Update(ctx, id, map[string]any{"status": string(StatusRemoved)}, now); err != nil {
		return notFoundOr(err)
	}
	if err := s.store.DeleteInvites(ctx, id); err != nil {
		slog.Error("delete member invites failed", "member_id", id, "error", err)
	}

	s.releaseSeat(ctx, orgID)
	return nil
}

// ResendInvite выдаёт новую ссылку: прежняя перестаёт работать.
func (s *Service) ResendInvite(ctx context.Context, orgID, id string) error {
	m, err := s.Get(ctx, orgID, id)
	if err != nil {
		return err
	}
	if m.Status == StatusRemoved {
		return apperr.Invalid("member is removed")
	}

	org, err := s.orgs.GetByID(ctx, orgID)
	if err != nil {
		return notFoundOr(err)
	}
	return s.sendInvite(ctx, m, org)
}

// RotateSubToken мгновенно обрывает доступ по старой ссылке, не трогая панель.
// Уже настроенные клиенты продолжат работать до обновления подписки — для
// настоящего отзыва нужна ещё и блокировка.
func (s *Service) RotateSubToken(ctx context.Context, orgID, id string) (*Member, error) {
	m, err := s.Get(ctx, orgID, id)
	if err != nil {
		return nil, err
	}

	token, err := secret.Token()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if err := s.store.SetSubToken(ctx, id, token, now); err != nil {
		return nil, notFoundOr(err)
	}

	m.SubToken = token
	m.SubTokenAt = &now
	return m, nil
}

// Join — переход по одноразовой ссылке из письма.
func (s *Service) Join(ctx context.Context, token string) (JoinInfo, error) {
	if strings.TrimSpace(token) == "" {
		return JoinInfo{}, apperr.ErrInviteInvalid
	}

	now := time.Now().UTC()

	invite, err := s.store.UseInvite(ctx, secret.Hash(token), now)
	if errors.Is(err, storage.ErrNotFound) {
		return JoinInfo{}, apperr.ErrInviteInvalid
	}
	if err != nil {
		return JoinInfo{}, err
	}

	m, err := s.store.GetByID(ctx, invite.MemberID)
	if err != nil {
		return JoinInfo{}, notFoundOr(err)
	}
	if m.Status == StatusRemoved {
		return JoinInfo{}, apperr.ErrInviteInvalid
	}

	if m.Status == StatusInvited {
		if err := s.store.Update(ctx, m.ID, map[string]any{"status": string(StatusActive)}, now); err != nil {
			return JoinInfo{}, err
		}
	}

	org, err := s.orgs.GetByID(ctx, m.OrganizationID)
	if err != nil {
		return JoinInfo{}, notFoundOr(err)
	}

	return JoinInfo{
		FullName:         m.FullName,
		Email:            m.Email,
		OrganizationName: org.Name,
		SubscriptionURL:  s.subscriptionURL(m.SubToken),
	}, nil
}

// Subscription отдаёт содержимое подписки. Единственное место кроме сверки,
// где вызывается панель.
func (s *Service) Subscription(ctx context.Context, token, userAgent string) (vpn.Subscription, error) {
	m, err := s.store.GetBySubToken(ctx, token)
	if errors.Is(err, storage.ErrNotFound) {
		// Без подробностей: ссылка либо есть, либо нет.
		return vpn.Subscription{}, apperr.ErrNotFound
	}
	if err != nil {
		return vpn.Subscription{}, err
	}

	if m.Status != StatusActive {
		return vpn.Subscription{}, apperr.ErrForbidden
	}

	org, err := s.orgs.GetByID(ctx, m.OrganizationID)
	if err != nil {
		return vpn.Subscription{}, notFoundOr(err)
	}
	if !org.Active(time.Now().UTC()) {
		return vpn.Subscription{}, apperr.ErrForbidden
	}

	// Пока сверка не завела пользователя, отдавать нечего. Проверяется
	// короткий идентификатор: именно он нужен панели для выдачи подписки.
	if m.RemnawaveShortUUID == "" || s.provider == nil {
		return vpn.Subscription{}, apperr.ErrSubscriptionNotReady
	}

	sub, err := s.provider.GetSubscription(ctx, m.RemnawaveShortUUID, userAgent)
	if errors.Is(err, vpn.ErrNotFound) {
		return vpn.Subscription{}, apperr.ErrSubscriptionNotReady
	}
	if err != nil {
		return vpn.Subscription{}, err
	}
	return sub, nil
}

// RecountSeats приводит счётчик мест в соответствие с реальностью: он
// расходится при сбоях между занятием места и вставкой сотрудника.
func (s *Service) RecountSeats(ctx context.Context) error {
	orgs, err := s.orgs.ListActive(ctx)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for i := range orgs {
		count, err := s.store.CountActive(ctx, orgs[i].ID)
		if err != nil {
			return err
		}
		if int(count) == orgs[i].SeatsUsed {
			continue
		}

		slog.Warn("seats counter drifted",
			"organization_id", orgs[i].ID, "was", orgs[i].SeatsUsed, "now", count)
		if err := s.orgs.SetSeatsUsed(ctx, orgs[i].ID, int(count), now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) SubscriptionURL(token string) string { return s.subscriptionURL(token) }

func (s *Service) subscriptionURL(token string) string {
	if token == "" {
		return ""
	}
	return strings.TrimRight(s.cfg.SubscriptionURL, "/") + subscriptionRoute + token
}

func (s *Service) releaseSeat(ctx context.Context, orgID string) {
	if err := s.orgs.ReleaseSeat(ctx, orgID, time.Now().UTC()); err != nil {
		slog.Error("release seat failed", "organization_id", orgID, "error", err)
	}
}

func (s *Service) sendInvite(ctx context.Context, m *Member, org *organization.Organization) error {
	token, err := secret.Token()
	if err != nil {
		return err
	}

	now := time.Now().UTC()

	// Прежние ссылки гасим: активной должна быть одна.
	if err := s.store.DeleteInvites(ctx, m.ID); err != nil {
		return err
	}
	if err := s.store.CreateInvite(ctx, &Invite{
		// В базе только хеш: утечка дампа не даёт действующих ссылок.
		TokenHash: secret.Hash(token),
		MemberID:  m.ID,
		ExpiresAt: now.Add(s.cfg.InviteTTL),
		CreatedAt: now,
	}); err != nil {
		return err
	}

	body, err := renderInvite(inviteEmailData{
		FullName:         m.FullName,
		OrganizationName: org.Name,
		// В письме только одноразовая ссылка. Ссылку подписки сюда класть
		// нельзя: почта пересылается и лежит в архивах, а подписка — это
		// фактически пароль от VPN компании.
		JoinURL:        strings.TrimRight(s.cfg.FrontendURL, "/") + "/join/" + url.QueryEscape(token),
		ExpiresInHours: int(s.cfg.InviteTTL.Hours()),
		SupportEmail:   s.cfg.SupportEmail,
	})
	if err != nil {
		return err
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		sendCtx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.mailer.Send(sendCtx, m.Email, "Подключение к VPN компании", body); err != nil {
			slog.Error("member invite email failed", "email", m.Email, "error", err)
		}
	}()
	return nil
}

type inviteEmailData struct {
	FullName         string
	OrganizationName string
	JoinURL          string
	ExpiresInHours   int
	SupportEmail     string
}

// Шаблон общий с приглашением админа по вёрстке, поэтому имена плейсхолдеров
// совпадают с ним. text/template, а не html/template: последний вырезает
// условные комментарии для Outlook. Значения экранируются вручную.
var inviteTemplate = template.Must(template.New("member_invite").Parse(templates.MemberInvite))

func renderInvite(data inviteEmailData) (string, error) {
	var buf bytes.Buffer

	err := inviteTemplate.Execute(&buf, struct {
		InviterName      string
		OrganizationName string
		InviteURL        string
		ExpiresInHours   int
		SupportEmail     string
	}{
		InviterName:      html.EscapeString(data.FullName),
		OrganizationName: html.EscapeString(data.OrganizationName),
		InviteURL:        html.EscapeString(data.JoinURL),
		ExpiresInHours:   data.ExpiresInHours,
		SupportEmail:     html.EscapeString(data.SupportEmail),
	})
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}

func normalizeEmail(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return "", apperr.Invalid("email is required")
	}
	if len(normalized) > 254 {
		return "", apperr.Invalid("email is too long")
	}
	if _, err := mail.ParseAddress(normalized); err != nil {
		return "", apperr.Invalid("email is not valid")
	}
	return normalized, nil
}

func validateName(value string) (string, error) {
	name := strings.TrimSpace(value)
	if name == "" {
		return "", apperr.Invalid("full_name is required")
	}
	if len(name) > maxNameLength {
		return "", apperr.Invalid("full_name is too long")
	}
	return name, nil
}

func validateDeviceLimit(value int) (int, error) {
	if value == 0 {
		return defaultDevices, nil
	}
	if value < 0 || value > maxDeviceLimit {
		return 0, apperr.Invalid("device_limit must be between 1 and %d", maxDeviceLimit)
	}
	return value, nil
}

func notFoundOr(err error) error {
	switch {
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, storage.ErrInvalidID):
		return apperr.ErrNotFound
	case errors.Is(err, storage.ErrDuplicate):
		return apperr.ErrEmailExists
	default:
		return err
	}
}
