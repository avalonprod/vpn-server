package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/user"
	"github.com/spaceszone/vpn-server/internal/vpn"
)

const (
	codeCappedPositionLost      = 136
	codeChangeStreamFatal       = 280
	codeChangeStreamHistoryLost = 286
	codeInvalidResumeToken      = 260

	defaultInterval     = 30 * time.Second
	batchSize           = 200
	staleEvery          = 20
	maxReportedFailures = 5
	welcomeBatch        = 50
	defaultWelcomeRetry = 5 * time.Minute
)

type Config struct {
	Interval          time.Duration
	Squad             string
	WelcomeRetryAfter time.Duration
}

type Notifier interface {
	UserProvisioned(ctx context.Context, userID string) error
}

type Reconciler struct {
	orgs     *organization.Store
	users    *user.Store
	notify   Notifier
	state    *StateStore
	provider vpn.Provider
	cfg      Config

	wake      chan struct{}
	round     int
	squadUUID string
}

func New(orgs *organization.Store, users *user.Store,
	state *StateStore, provider vpn.Provider, notify Notifier, cfg Config) *Reconciler {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	if cfg.WelcomeRetryAfter <= 0 {
		cfg.WelcomeRetryAfter = defaultWelcomeRetry
	}

	return &Reconciler{
		orgs:     orgs,
		users:    users,
		notify:   notify,
		state:    state,
		provider: provider,
		cfg:      cfg,
		wake:     make(chan struct{}, 1),
	}
}

func (r *Reconciler) Run(ctx context.Context) {
	go r.watch(ctx)

	ticker := time.NewTicker(r.cfg.Interval)
	defer ticker.Stop()

	slog.Info("reconciler started", "interval", r.cfg.Interval)

	for {
		err := r.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("reconcile pass failed", "error", err)
		}

		if err != nil {
			select {
			case <-ctx.Done():
				slog.Info("reconciler stopped")
				return
			case <-ticker.C:
			}
			r.drainWake()
			continue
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

func (r *Reconciler) squad(ctx context.Context) (string, error) {
	if r.squadUUID != "" {
		return r.squadUUID, nil
	}

	uuid, err := r.provider.ResolveSquad(ctx, r.cfg.Squad)
	if err != nil {
		return "", fmt.Errorf("reconcile: squad %q: %w", r.cfg.Squad, err)
	}

	slog.Info("squad resolved", "squad", r.cfg.Squad, "uuid", uuid)
	r.squadUUID = uuid
	return uuid, nil
}

func (r *Reconciler) drainWake() {
	select {
	case <-r.wake:
	default:
	}
}

func (r *Reconciler) RunOnce(ctx context.Context) error {
	r.round++

	var failures []error
	if err := r.reconcileEntitlements(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := r.reconcileMembers(ctx); err != nil {
		failures = append(failures, err)
	}
	if err := r.deliverWelcome(ctx); err != nil {
		failures = append(failures, err)
	}

	if r.round%staleEvery == 0 {
		if err := r.reconcileStale(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (r *Reconciler) reconcileEntitlements(ctx context.Context) error {
	orgs, err := r.orgs.ListEntitlementDrift(ctx, batchSize)
	if err != nil {
		return err
	}

	var failures []error
	for i := range orgs {
		if err := r.applyEntitlement(ctx, &orgs[i]); err != nil {
			failures = append(failures, fmt.Errorf("organization %s: %w", orgs[i].ID, err))
			if ctx.Err() != nil {
				break
			}
		}
	}
	return firstErrors(failures)
}

func (r *Reconciler) applyEntitlement(ctx context.Context, org *organization.Organization) error {
	now := time.Now().UTC()
	current := org.Entitlement(now)

	if err := r.users.MarkOrganizationDirty(ctx, org.ID, now); err != nil {
		return err
	}
	stamped, err := r.orgs.MarkEntitlementSynced(ctx, org.ID, current)
	if err != nil {
		return err
	}
	if !stamped {
		slog.Warn("organization access changed again while it was being sent out, "+
			"the next pass will pick it up",
			"organization_id", org.ID, "enabled", current.Enabled,
			"traffic_limit", current.TrafficLimit)
		return nil
	}

	slog.Info("organization access changed, members requeued",
		"organization_id", org.ID, "enabled", current.Enabled,
		"traffic_limit", current.TrafficLimit)
	return nil
}

func (r *Reconciler) reconcileMembers(ctx context.Context) error {
	if _, err := r.squad(ctx); err != nil {
		return err
	}

	var (
		failures []error
		retry    []string
	)

	for range batchSize {
		m, err := r.users.ClaimDirty(ctx)
		if errors.Is(err, storage.ErrNotFound) {
			break
		}
		if err != nil {
			failures = append(failures, err)
			break
		}

		if err := r.applyMember(ctx, m); err != nil {
			failures = append(failures, fmt.Errorf("user %s: %w", m.ID, err))
			retry = append(retry, m.ID)
			r.rememberFailure(ctx, m.ID, err)
			if ctx.Err() != nil || errors.Is(err, vpn.ErrUnavailable) {
				break
			}
		}
	}

	for _, id := range retry {
		r.requeueMember(ctx, id)
	}
	return firstErrors(failures)
}

func firstErrors(failures []error) error {
	if len(failures) <= maxReportedFailures {
		return errors.Join(failures...)
	}

	reported := append([]error(nil), failures[:maxReportedFailures]...)
	reported = append(reported, fmt.Errorf("и ещё %d похожих", len(failures)-maxReportedFailures))
	return errors.Join(reported...)
}

func (r *Reconciler) deliverWelcome(ctx context.Context) error {
	if r.notify == nil {
		return nil
	}

	var failures []error
	sent := 0

	for range welcomeBatch {
		m, err := r.users.ClaimWelcome(ctx, r.cfg.WelcomeRetryAfter, time.Now().UTC())
		if errors.Is(err, storage.ErrNotFound) {
			break
		}
		if err != nil {
			failures = append(failures, err)
			break
		}

		slog.Info("sending welcome", "user_id", m.ID, "email", m.Email)
		if err := r.notify.UserProvisioned(ctx, m.ID); err != nil {
			failures = append(failures, fmt.Errorf("welcome for %s: %w", m.ID, err))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		sent++
	}

	if sent > 0 {
		slog.Info("welcome emails delivered", "count", sent)
	}
	return firstErrors(failures)
}

func (r *Reconciler) applyMember(ctx context.Context, m *user.User) error {
	org, err := r.orgs.GetByID(ctx, m.OrganizationID)
	if err != nil {
		return err
	}

	if m.Status == user.StatusRemoved {
		return r.removeMember(ctx, m)
	}

	squadUUID, err := r.squad(ctx)
	if err != nil {
		return err
	}

	username := userName(org.Slug, m.ID)
	account, err := r.provider.EnsureUser(ctx, vpn.UserSpec{
		Username:     username,
		SquadUUIDs:   []string{squadUUID},
		TrafficLimit: org.TrafficLimitBytes,
		DeviceLimit:  m.DeviceLimit,
		Enabled:      memberEnabled(org, m),
	})
	if err != nil {
		return fmt.Errorf("reconcile: user %s: %w", username, err)
	}

	if account.UUID == m.RemnawaveUUID &&
		account.ShortUUID == m.RemnawaveShortUUID &&
		username == m.RemnawaveUsername {
		return r.users.TouchSynced(ctx, m.ID, time.Now().UTC())
	}

	if err := r.users.SetProvisioned(ctx, m.ID,
		account.UUID, account.ShortUUID, username, time.Now().UTC()); err != nil {
		return err
	}

	slog.Info("user provisioned",
		"user_id", m.ID, "username", username, "rw_uuid", account.UUID)
	return nil
}

func (r *Reconciler) removeMember(ctx context.Context, m *user.User) error {
	if m.RemnawaveUUID == "" {
		return r.users.TouchSynced(ctx, m.ID, time.Now().UTC())
	}

	if err := r.provider.DeleteUser(ctx, m.RemnawaveUUID, m.RemnawaveShortUUID); err != nil {
		return fmt.Errorf("reconcile: delete user %s: %w", m.RemnawaveUsername, err)
	}
	return r.users.ClearProvisioned(ctx, m.ID, time.Now().UTC())
}

func (r *Reconciler) reconcileStale(ctx context.Context) error {
	members, err := r.users.ListStale(ctx, batchSize)
	if err != nil {
		return err
	}

	var failures []error
	for i := range members {
		if err := r.applyMember(ctx, &members[i]); err != nil {
			failures = append(failures, fmt.Errorf("user %s: %w", members[i].ID, err))
			r.rememberFailure(ctx, members[i].ID, err)
			if ctx.Err() != nil || errors.Is(err, vpn.ErrUnavailable) {
				break
			}
		}
	}
	return firstErrors(failures)
}

func (r *Reconciler) rememberFailure(ctx context.Context, id string, reason error) {
	if ctx.Err() != nil {
		return
	}
	if err := r.users.SetSyncError(ctx, id, reason.Error()); err != nil {
		slog.Error("save sync error failed", "user_id", id, "error", err)
	}
}

func (r *Reconciler) requeueMember(ctx context.Context, id string) {
	if err := r.users.MarkDirty(ctx, id, time.Now().UTC()); err != nil {
		slog.Error("requeue member failed", "member_id", id, "error", err)
	}
}

func (r *Reconciler) watch(ctx context.Context) {
	for ctx.Err() == nil {
		err := r.watchOnce(ctx)
		if err == nil || ctx.Err() != nil {
			continue
		}

		slog.Error("change stream failed, will retry", "error", err)

		if resumeTokenRejected(err) {
			slog.Warn("resume token is no longer usable, starting from the current moment")
			if err := r.state.ClearResumeToken(ctx); err != nil {
				slog.Error("clear resume token failed", "error", err)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func resumeTokenRejected(err error) bool {
	var cmdErr mongo.CommandError
	if !errors.As(err, &cmdErr) {
		return false
	}

	switch cmdErr.Code {
	case codeChangeStreamFatal, codeChangeStreamHistoryLost, codeInvalidResumeToken, codeCappedPositionLost:
		return true
	}
	return false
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

func userName(slug, memberID string) string {
	suffix := memberID
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	return strings.ToLower(slug + "-" + suffix)
}
