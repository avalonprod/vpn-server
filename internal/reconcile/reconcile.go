package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/location"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

const (
	defaultInterval = 30 * time.Second
	batchSize       = 200
	staleEvery      = 20
	blockedLimit    = 3
)

type Config struct {
	Interval time.Duration
}

type Notifier interface {
	UserProvisioned(ctx context.Context, userID string) error
}

type Reconciler struct {
	orgs      *organization.Store
	users     *user.Store
	notify    Notifier
	locations *location.Store
	state     *StateStore
	provider  vpn.Provider
	cfg       Config

	wake  chan struct{}
	round int

	allTags      []string
	allTagsKnown bool
}

func New(orgs *organization.Store, users *user.Store, locations *location.Store,
	state *StateStore, provider vpn.Provider, notify Notifier, cfg Config) *Reconciler {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}

	return &Reconciler{
		orgs:      orgs,
		users:     users,
		notify:    notify,
		locations: locations,
		state:     state,
		provider:  provider,
		cfg:       cfg,
		wake:      make(chan struct{}, 1),
	}
}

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
			r.requeueOrganization(ctx, org.ID)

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
		if err := r.users.MarkOrganizationDirty(ctx, org.ID, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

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
	blocked := 0

	for range batchSize {
		m, err := r.users.ClaimDirty(ctx, time.Now().UTC())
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
			if blocked >= blockedLimit {
				return nil
			}
		}
	}
	return nil
}

func (r *Reconciler) applyMember(ctx context.Context, m *user.User) (bool, error) {
	org, err := r.orgs.GetByID(ctx, m.OrganizationID)
	if err != nil {
		return false, err
	}

	if m.Status == user.StatusRemoved {
		return true, r.removeMember(ctx, m)
	}

	if org.SquadUUID == "" {
		r.requeueMember(ctx, m.ID)
		slog.Warn("member is waiting for organization squad",
			"member_id", m.ID, "organization", org.Slug,
			"reason", "squad is not created yet, see previous errors or wait for the next pass")
		return false, nil
	}

	username := userName(org.Slug, m.ID)
	account, err := r.provider.EnsureUser(ctx, vpn.UserSpec{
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

	if account.UUID == m.RemnawaveUUID &&
		account.ShortUUID == m.RemnawaveShortUUID &&
		username == m.RemnawaveUsername {
		return true, nil
	}

	slog.Info("user provisioned", "user_id", m.ID, "username", username)
	if err := r.users.SetProvisioned(ctx, m.ID, account.UUID, account.ShortUUID, username, time.Now().UTC()); err != nil {
		return false, err
	}

	if r.notify != nil {
		if err := r.notify.UserProvisioned(ctx, m.ID); err != nil {
			slog.Error("notify provisioned failed", "user_id", m.ID, "error", err)
		}
	}
	return true, nil
}

func (r *Reconciler) removeMember(ctx context.Context, m *user.User) error {
	if m.RemnawaveUUID == "" {
		return nil
	}

	if err := r.provider.DeleteUser(ctx, m.RemnawaveUUID); err != nil {
		return fmt.Errorf("reconcile: delete user %s: %w", m.RemnawaveUsername, err)
	}
	return r.users.ClearProvisioned(ctx, m.ID, time.Now().UTC())
}

func (r *Reconciler) reconcileStale(ctx context.Context) error {
	members, err := r.users.ListStale(ctx, batchSize)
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
	if err := r.users.MarkDirty(ctx, id, time.Now().UTC()); err != nil {
		slog.Error("requeue member failed", "member_id", id, "error", err)
	}
}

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

	stream, err := r.users.Watch(ctx, token)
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

func memberEnabled(org *organization.Organization, m *user.User) bool {
	if !org.Active(time.Now().UTC()) {
		return false
	}
	return m.Status == user.StatusActive || m.Status == user.StatusInvited
}

func expiry(org *organization.Organization) time.Time {
	if org.ExpiresAt != nil {
		return *org.ExpiresAt
	}
	return time.Now().UTC().AddDate(10, 0, 0)
}

func squadName(slug string) string { return "org-" + slug }

func userName(slug, memberID string) string {
	suffix := memberID
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	return strings.ToLower(slug + "-" + suffix)
}
