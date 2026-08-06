package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/member"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

const (
	defaultInterval = 30 * time.Second
	// Сколько записей забирается за один проход: ограничение не даёт одному
	// проходу занять воркер надолго и заморозить реакцию на новые события.
	batchSize = 200
	// Полная выверка отставших запускается не каждый проход: это защита от
	// падения между захватом записи и записью результата, а не основной путь.
	staleEvery = 20
	// Сколько подряд застрявших записей терпим, прежде чем отложить проход:
	// если упёрлись, остальные упрутся в то же самое.
	blockedLimit = 3
)

type Config struct {
	Interval time.Duration
}

// Reconciler приводит состояние панели в соответствие с базой. Это единственное
// место, откуда вызывается провайдер для управления: хендлеры только помечают
// записи, поэтому недоступность панели не ломает работу с API.
type Reconciler struct {
	orgs      *organization.Store
	members   *member.Store
	locations *location.Store
	state     *StateStore
	provider  vpn.Provider
	cfg       Config

	// wake — сигнал «есть работа» от потока изменений. Буфер на единицу:
	// нескольким событиям подряд соответствует один проход.
	wake  chan struct{}
	round int

	// allTags — теги всех инбаундов панели, кэш на один проход. Организации
	// без явного выбора локаций получают их все, и спрашивать панель заново
	// на каждую организацию незачем.
	allTags      []string
	allTagsKnown bool
}

func New(orgs *organization.Store, members *member.Store, locations *location.Store,
	state *StateStore, provider vpn.Provider, cfg Config) *Reconciler {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}

	return &Reconciler{
		orgs:      orgs,
		members:   members,
		locations: locations,
		state:     state,
		provider:  provider,
		cfg:       cfg,
		wake:      make(chan struct{}, 1),
	}
}

// Run ведёт сверку до отмены контекста: реагирует на изменения в базе и
// подстраховывается таймером на случай, если поток изменений оборвался.
func (r *Reconciler) Run(ctx context.Context) {
	go r.watch(ctx)

	ticker := time.NewTicker(r.cfg.Interval)
	defer ticker.Stop()

	slog.Info("reconciler started", "interval", r.cfg.Interval)

	for {
		if err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("reconcile pass failed", "error", err)
		}

		select {
		case <-ctx.Done():
			slog.Info("reconciler stopped")
			return
		case <-ticker.C:
		case <-r.wake:
		}
	}
}

// RunOnce делает один проход. Идемпотентен: повторный вызов без изменений
// в базе не приводит к записи в панель.
func (r *Reconciler) RunOnce(ctx context.Context) error {
	r.round++
	r.allTags, r.allTagsKnown = nil, false

	if err := r.reconcileOrganizations(ctx); err != nil {
		return err
	}
	if err := r.reconcileMembers(ctx); err != nil {
		return err
	}

	if r.round%staleEvery == 0 {
		return r.reconcileStale(ctx)
	}
	return nil
}

func (r *Reconciler) reconcileOrganizations(ctx context.Context) error {
	if err := r.reconcileDirtyOrganizations(ctx); err != nil {
		return err
	}
	return r.reconcileOrganizationsWithoutSquad(ctx)
}

// reconcileOrganizationsWithoutSquad подбирает тех, кто выпал из очереди:
// флаг снят, а сквада нет. Без этого прохода одна оборванная сверка оставляла
// организацию без доступа навсегда.
func (r *Reconciler) reconcileOrganizationsWithoutSquad(ctx context.Context) error {
	orgs, err := r.orgs.ListNeedingSquad(ctx, batchSize)
	if err != nil {
		return err
	}

	for i := range orgs {
		org := &orgs[i]

		slog.Warn("organization has no squad, reconciling out of queue",
			"organization", org.Slug, "dirty", org.Dirty)

		if err := r.applyOrganization(ctx, org); err != nil {
			if err := r.orgs.SetSyncError(ctx, org.ID, err.Error(), time.Now().UTC()); err != nil {
				slog.Error("save sync error failed", "organization", org.Slug, "error", err)
			}
			return err
		}
		if org.SyncError != "" {
			if err := r.orgs.ClearSyncError(ctx, org.ID); err != nil {
				slog.Error("clear sync error failed", "organization", org.Slug, "error", err)
			}
		}
	}
	return nil
}

func (r *Reconciler) reconcileDirtyOrganizations(ctx context.Context) error {
	for range batchSize {
		org, err := r.orgs.ClaimDirty(ctx, time.Now().UTC())
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		if err := r.applyOrganization(ctx, org); err != nil {
			// Флаг возвращается: работа не сделана, и следующий проход должен
			// её увидеть. Иначе недоступность панели потеряла бы изменение.
			r.requeueOrganization(ctx, org.ID)

			// Причина сохраняется на организации: без этого «сквад не создался»
			// видно только в логе, и то если знать, что искать.
			if err := r.orgs.SetSyncError(ctx, org.ID, err.Error(), time.Now().UTC()); err != nil {
				slog.Error("save sync error failed", "organization", org.Slug, "error", err)
			}
			return err
		}

		if org.SyncError != "" {
			if err := r.orgs.ClearSyncError(ctx, org.ID); err != nil {
				slog.Error("clear sync error failed", "organization", org.Slug, "error", err)
			}
		}
	}
	return nil
}

func (r *Reconciler) applyOrganization(ctx context.Context, org *organization.Organization) error {
	tags, err := r.inboundTags(ctx, org.Locations)
	if err != nil {
		return err
	}

	if len(tags) == 0 {
		// Теперь это означает, что в самой панели нет ни одного инбаунда:
		// подключаться некуда независимо от наших настроек.
		slog.Warn("panel has no inbounds, access will not work",
			"organization", org.Slug, "locations", org.Locations,
			"hint", "create inbounds in Remnawave config profiles")
	}

	squadUUID, err := r.provider.EnsureSquad(ctx, squadName(org.Slug), tags)
	if err != nil {
		return fmt.Errorf("reconcile: squad for %s: %w", org.Slug, err)
	}

	slog.Info("organization squad ensured",
		"organization", org.Slug, "squad", squadUUID, "inbound_tags", len(tags))

	if squadUUID != org.SquadUUID {
		if err := r.orgs.SetSquadUUID(ctx, org.ID, squadUUID, time.Now().UTC()); err != nil {
			return err
		}
		// Сквад появился или сменился — сотрудников надо переприсвоить.
		if err := r.members.MarkOrganizationDirty(ctx, org.ID, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

// inboundTags собирает теги для сквада организации.
//
// Пустой список локаций означает «все серверы, которые есть в панели», а не
// «никаких»: организация по умолчанию пользуется тем, что развёрнуто. Явный
// выбор локаций нужен, когда компании продаётся конкретный набор регионов.
func (r *Reconciler) inboundTags(ctx context.Context, codes []string) ([]string, error) {
	if len(codes) == 0 {
		return r.allInboundTags(ctx)
	}

	locations, err := r.locations.ListByCodes(ctx, codes)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	tags := make([]string, 0, len(locations))
	for _, loc := range locations {
		for _, tag := range loc.InboundTags {
			if tag == "" || seen[tag] {
				continue
			}
			seen[tag] = true
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

// allInboundTags — все теги панели, один запрос на проход.
func (r *Reconciler) allInboundTags(ctx context.Context) ([]string, error) {
	if r.allTagsKnown {
		return r.allTags, nil
	}

	inbounds, err := r.provider.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}

	tags := make([]string, 0, len(inbounds))
	for _, inbound := range inbounds {
		if inbound.Tag != "" {
			tags = append(tags, inbound.Tag)
		}
	}

	r.allTags, r.allTagsKnown = tags, true
	return tags, nil
}

func (r *Reconciler) reconcileMembers(ctx context.Context) error {
	// blocked считает записи, которые вернулись в очередь, не сдвинувшись:
	// без этого счётчика цикл забирал бы одного и того же сотрудника снова и
	// снова до конца пачки — молча, без единой записи в лог.
	blocked := 0

	for range batchSize {
		m, err := r.members.ClaimDirty(ctx, time.Now().UTC())
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		done, err := r.applyMember(ctx, m)
		if err != nil {
			r.requeueMember(ctx, m.ID)
			return err
		}
		if !done {
			blocked++
			// Все оставшиеся упрутся в то же самое: ждём следующего прохода.
			if blocked >= blockedLimit {
				return nil
			}
		}
	}
	return nil
}

// applyMember возвращает done=false, если сотрудника обработать пока нельзя:
// он возвращается в очередь, и это не ошибка, но и не прогресс.
func (r *Reconciler) applyMember(ctx context.Context, m *member.Member) (bool, error) {
	org, err := r.orgs.GetByID(ctx, m.OrganizationID)
	if err != nil {
		return false, err
	}

	if m.Status == member.StatusRemoved {
		return true, r.removeMember(ctx, m)
	}

	// Пока сквада нет, заводить пользователя некуда. Причину называем вслух:
	// иначе «сотрудник создан, а доступа нет» выглядит как полная тишина.
	if org.SquadUUID == "" {
		r.requeueMember(ctx, m.ID)
		slog.Warn("member is waiting for organization squad",
			"member_id", m.ID, "organization", org.Slug,
			"reason", "squad is not created yet, see previous errors or wait for the next pass")
		return false, nil
	}

	username := userName(org.Slug, m.ID)
	user, err := r.provider.EnsureUser(ctx, vpn.UserSpec{
		Username:     username,
		SquadUUIDs:   []string{org.SquadUUID},
		TrafficLimit: org.TrafficLimitBytes,
		ExpiresAt:    expiry(org),
		DeviceLimit:  m.DeviceLimit,
		Enabled:      memberEnabled(org, m),
	})
	if err != nil {
		return false, fmt.Errorf("reconcile: user %s: %w", username, err)
	}

	// Короткий идентификатор входит в сравнение: у сотрудников, заведённых
	// до его появления, он пуст, и без этого они бы его не получили.
	if user.UUID == m.RemnawaveUUID &&
		user.ShortUUID == m.RemnawaveShortUUID &&
		username == m.RemnawaveUsername {
		return true, nil
	}

	slog.Info("member provisioned", "member_id", m.ID, "username", username)
	return true, r.members.SetProvisioned(ctx, m.ID, user.UUID, user.ShortUUID, username, time.Now().UTC())
}

func (r *Reconciler) removeMember(ctx context.Context, m *member.Member) error {
	if m.RemnawaveUUID == "" {
		return nil
	}

	if err := r.provider.DeleteUser(ctx, m.RemnawaveUUID); err != nil {
		return fmt.Errorf("reconcile: delete user %s: %w", m.RemnawaveUsername, err)
	}
	return r.members.ClearProvisioned(ctx, m.ID, time.Now().UTC())
}

// reconcileStale подбирает записи, обработка которых оборвалась после снятия
// флага: сам флаг уже снят, и без этого прохода они остались бы забытыми.
func (r *Reconciler) reconcileStale(ctx context.Context) error {
	members, err := r.members.ListStale(ctx, batchSize)
	if err != nil {
		return err
	}

	for i := range members {
		if _, err := r.applyMember(ctx, &members[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reconciler) requeueOrganization(ctx context.Context, id string) {
	if err := r.orgs.MarkDirty(ctx, id, time.Now().UTC()); err != nil {
		slog.Error("requeue organization failed", "organization_id", id, "error", err)
	}
}

func (r *Reconciler) requeueMember(ctx context.Context, id string) {
	if err := r.members.MarkDirty(ctx, id, time.Now().UTC()); err != nil {
		slog.Error("requeue member failed", "member_id", id, "error", err)
	}
}

// watch слушает изменения сотрудников и будит сверку. Поток восстанавливается
// с сохранённого места, чтобы перезапуск не потерял события.
func (r *Reconciler) watch(ctx context.Context) {
	for ctx.Err() == nil {
		if err := r.watchOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("change stream failed, will retry", "error", err)

			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
}

func (r *Reconciler) watchOnce(ctx context.Context) error {
	token, err := r.state.LoadResumeToken(ctx)
	if err != nil {
		return err
	}

	stream, err := r.members.Watch(ctx, token)
	if err != nil {
		return err
	}
	defer stream.Close(context.WithoutCancel(ctx))

	slog.Info("change stream opened", "resumed", len(token) > 0)

	for stream.Next(ctx) {
		if err := r.state.SaveResumeToken(ctx, stream.ResumeToken()); err != nil {
			slog.Error("save resume token failed", "error", err)
		}

		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
	return stream.Err()
}

func memberEnabled(org *organization.Organization, m *member.Member) bool {
	if !org.Active(time.Now().UTC()) {
		return false
	}
	return m.Status == member.StatusActive || m.Status == member.StatusInvited
}

// expiry: у организации без срока пользователь всё равно должен иметь дату —
// панель требует её обязательно. Берём заведомо далёкую.
func expiry(org *organization.Organization) time.Time {
	if org.ExpiresAt != nil {
		return *org.ExpiresAt
	}
	return time.Now().UTC().AddDate(10, 0, 0)
}

func squadName(slug string) string { return "org-" + slug }

// userName строго детерминировано: по нему сверка находит пользователя в
// панели, даже если UUID потерялся на нашей стороне. Email не годится — он
// меняется, и в нём есть символы, которых панель может не принять.
func userName(slug, memberID string) string {
	suffix := memberID
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	return strings.ToLower(slug + "-" + suffix)
}
