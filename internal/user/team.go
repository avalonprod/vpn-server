package user

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/organization"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/internal/vpn"
	"github.com/spaceszone/vpn-server/pkg/hasher"
	"github.com/spaceszone/vpn-server/pkg/mailer"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

const (
	defaultPerPage = 20
	maxPerPage     = 100
	maxQueryLength = 200
	maxDeviceLimit = 100
	defaultDevices = 3
)

func (s *Service) Create(ctx context.Context, actor *User, inp CreateUserReq) (*User, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Role.Staff() {
		return nil, apperr.ErrForbidden
	}

	role := inp.Role
	if role == "" {
		role = RoleUser
	}
	if role != RoleUser && role != RoleAdmin {
		return nil, apperr.Invalid("role must be admin or user")
	}

	email := normalizeEmail(inp.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	deviceLimit := inp.DeviceLimit
	if deviceLimit == 0 {
		deviceLimit = defaultDevices
	}
	deviceLimit, err := validateDeviceLimit(deviceLimit)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(inp.Name)
	if role == RoleUser {
		if name, err = validateName(inp.Name, "name"); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()

	org, err := s.organizations.TakeSeat(ctx, actor.OrganizationID, now)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, apperr.ErrNoSeats
	}
	if err != nil {
		return nil, err
	}

	created, err := newUser(actor.OrganizationID, canonicalEmail(inp.Email), email,
		name, role, deviceLimit, now)
	if err != nil {
		s.releaseSeat(ctx, actor.OrganizationID)
		return nil, err
	}
	created.Dirty = true
	created.DirtyAt = &now

	if err := s.store.Create(ctx, created); err != nil {
		s.releaseSeat(ctx, actor.OrganizationID)
		if errors.Is(err, storage.ErrDuplicate) {
			return nil, apperr.ErrEmailExists
		}
		return nil, err
	}

	if role == RoleAdmin {
		if err := s.sendInvite(ctx, created, actor, org.Name); err != nil {
			slog.Error("invite email failed", "user_id", created.ID, "error", err)
		}
	}

	s.record(ctx, actor, activity.ActionUserCreated, activity.TypeCreate, created.Email)
	return created, nil
}

func newUser(organizationID, email, emailLC, name string,
	role Role, deviceLimit int, now time.Time) (*User, error) {

	subToken, err := secret.Token()
	if err != nil {
		return nil, err
	}

	person := &User{
		ID:             storage.NewID(),
		OrganizationID: organizationID,
		Name:           name,
		Email:          email,
		EmailLC:        emailLC,
		Role:           role,
		Status:         initialStatus(role),
		EmailVerified:  role == RoleUser,
		DeviceLimit:    deviceLimit,
		SubToken:       subToken,
		SubTokenAt:     &now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if role == RoleUser {
		person.VerifiedAt = &now
	}
	return person, nil
}

func initialStatus(role Role) Status {
	if role == RoleAdmin {
		return StatusInvited
	}
	return StatusActive
}

func (s *Service) List(ctx context.Context, actor *User, params ListParams) (Page, error) {
	if !actor.Role.Staff() {
		return Page{}, apperr.ErrForbidden
	}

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
	if params.Role != "" && params.Role != RoleAdmin && params.Role != RoleUser {
		return Page{}, apperr.Invalid("role must be admin or user")
	}
	params.OrganizationID = actor.OrganizationID

	users, total, err := s.store.List(ctx, params)
	if err != nil {
		return Page{}, err
	}

	totalPages := int((total + int64(params.PerPage) - 1) / int64(params.PerPage))
	return Page{
		Items:      UserResponses(users),
		Page:       params.Page,
		PerPage:    params.PerPage,
		Total:      total,
		TotalPages: totalPages,
	}, nil
}

func (s *Service) Get(ctx context.Context, actor *User, id string) (*User, error) {
	if !actor.Role.Staff() {
		return nil, apperr.ErrForbidden
	}
	return s.fromSameOrganization(ctx, actor, id)
}

func (s *Service) Update(ctx context.Context, actor *User, id string, inp UpdateUserReq) (*User, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Role.Staff() {
		return nil, apperr.ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if target.Role == RoleOwner {
		return nil, apperr.ErrForbidden
	}
	if target.Status == StatusRemoved {
		return nil, apperr.Invalid("user is removed")
	}

	fields := map[string]any{}

	if inp.Name != nil {
		name, err := validateName(*inp.Name, "name")
		if err != nil {
			return nil, err
		}
		fields["name"] = name
		target.Name = name
	}
	if inp.DeviceLimit != nil {
		limit, err := validateDeviceLimit(*inp.DeviceLimit)
		if err != nil {
			return nil, err
		}
		fields["device_limit"] = limit
		target.DeviceLimit = limit
	}
	if inp.Status != nil {
		if *inp.Status != StatusActive && *inp.Status != StatusSuspended {
			return nil, apperr.Invalid("status must be active or suspended")
		}
		if *inp.Status == StatusActive && target.Role.Staff() && !target.HasPassword() {
			return nil, apperr.Invalid("user has not accepted the invitation yet")
		}
		fields["status"] = string(*inp.Status)
		target.Status = *inp.Status
	}

	if len(fields) == 0 {
		return target, nil
	}

	now := time.Now().UTC()
	if err := s.store.Update(ctx, id, fields, now); err != nil {
		return nil, notFoundOr(err)
	}
	target.UpdatedAt = now

	if inp.Status != nil && *inp.Status == StatusSuspended {
		if err := s.sessions.DeleteByUser(ctx, id); err != nil {
			slog.Error("delete sessions of suspended user failed", "user_id", id, "error", err)
		}
	}

	s.record(ctx, actor, activity.ActionUserUpdated, activity.TypeUpdate, target.Email)
	return target, nil
}

func (s *Service) Remove(ctx context.Context, actor *User, id string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Role.Staff() {
		return apperr.ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, id)
	if err != nil {
		return err
	}
	if target.Role == RoleOwner {
		return apperr.ErrForbidden
	}
	if target.ID == actor.ID {
		return apperr.Invalid("cannot delete yourself")
	}
	if target.Status == StatusRemoved {
		return nil
	}

	now := time.Now().UTC()
	removed, err := s.store.MarkRemoved(ctx, id, now)
	if err != nil {
		return notFoundOr(err)
	}
	if !removed {
		return nil
	}

	if err := s.store.DeleteInvites(ctx, id); err != nil {
		slog.Error("delete invites failed", "user_id", id, "error", err)
	}
	if err := s.sessions.DeleteByUser(ctx, id); err != nil {
		slog.Error("delete sessions of removed user failed", "user_id", id, "error", err)
	}

	s.releaseSeat(ctx, actor.OrganizationID)
	s.record(ctx, actor, activity.ActionUserDeleted, activity.TypeDelete, target.Email)
	return nil
}

func (s *Service) ResendInvite(ctx context.Context, actor *User, id string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Role.Staff() {
		return apperr.ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, id)
	if err != nil {
		return err
	}
	if target.Status == StatusRemoved {
		return apperr.Invalid("user is removed")
	}

	org, err := s.organizations.GetByID(ctx, actor.OrganizationID)
	if err != nil {
		return notFoundOr(err)
	}

	if target.Role.Staff() && target.Status == StatusInvited {
		return s.sendInvite(ctx, target, actor, org.Name)
	}
	if !target.Provisioned() {
		return apperr.ErrSubscriptionNotReady
	}
	return s.sendSubscription(ctx, target, org.Name, "")
}

func (s *Service) AcceptInvite(ctx context.Context, inp AcceptInviteReq) error {
	if strings.TrimSpace(inp.Token) == "" {
		return apperr.ErrInviteInvalid
	}

	name, err := validateName(inp.Name, "name")
	if err != nil {
		return err
	}
	if err := validatePassword(inp.Password, inp.PasswordConfirm); err != nil {
		return err
	}

	now := time.Now().UTC()

	invite, err := s.store.GetInviteByTokenHash(ctx, secret.Hash(inp.Token), now)
	if errors.Is(err, storage.ErrNotFound) {
		return apperr.ErrInviteInvalid
	}
	if err != nil {
		return err
	}

	target, err := s.store.GetByID(ctx, invite.UserID)
	if err != nil {
		return apperr.ErrInviteInvalid
	}
	if target.Status != StatusInvited || !target.Role.Staff() {
		return apperr.ErrInviteInvalid
	}

	passwordHash, err := hasher.Hash(inp.Password)
	if err != nil {
		return err
	}

	now = time.Now().UTC()
	if err := s.store.ConsumeInvite(ctx, invite.ID, secret.Hash(inp.Token), now); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apperr.ErrInviteInvalid
		}
		return err
	}
	if err := s.store.Activate(ctx, target.ID, name, passwordHash, now); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apperr.ErrInviteInvalid
		}
		return err
	}

	target.Name = name
	s.record(ctx, target, activity.ActionUserJoined, activity.TypeCreate, target.Email)
	return nil
}

func (s *Service) InviteInfo(ctx context.Context, token string) (InviteInfo, error) {
	if strings.TrimSpace(token) == "" {
		return InviteInfo{}, apperr.ErrInviteInvalid
	}

	invite, err := s.store.GetInviteByTokenHash(ctx, secret.Hash(token), time.Now().UTC())
	if errors.Is(err, storage.ErrNotFound) {
		return InviteInfo{}, apperr.ErrInviteInvalid
	}
	if err != nil {
		return InviteInfo{}, err
	}

	target, err := s.store.GetByID(ctx, invite.UserID)
	if err != nil || target.Status != StatusInvited {
		return InviteInfo{}, apperr.ErrInviteInvalid
	}

	info := InviteInfo{Email: target.Email, ExpiresAt: invite.ExpiresAt}
	if org, err := s.organizations.GetByID(ctx, target.OrganizationID); err == nil {
		info.OrganizationName = org.Name
	}
	return info, nil
}

func (s *Service) Subscription(ctx context.Context, token, userAgent string) (vpn.Subscription, error) {
	target, err := s.store.GetBySubToken(ctx, token)
	if errors.Is(err, storage.ErrNotFound) {
		return vpn.Subscription{}, apperr.ErrNotFound
	}
	if err != nil {
		return vpn.Subscription{}, err
	}

	org, err := s.accessibleFor(ctx, target)
	if err != nil {
		return vpn.Subscription{}, err
	}
	if s.provider == nil {
		return vpn.Subscription{}, apperr.ErrSubscriptionNotReady
	}

	sub, err := s.provider.GetSubscription(ctx, target.RemnawaveShortUUID, userAgent)
	if errors.Is(err, vpn.ErrNotFound) {
		return vpn.Subscription{}, apperr.ErrSubscriptionNotReady
	}
	if err != nil {
		return vpn.Subscription{}, err
	}
	name := []rune(s.BrandingFor(org).Name)
	sub.ProfileTitle = string(name[:min(len(name), 25)])
	return sub, nil
}

func (s *Service) accessibleFor(ctx context.Context, target *User) (*organization.Organization, error) {
	if target.Status != StatusActive && target.Status != StatusInvited {
		return nil, apperr.ErrForbidden
	}

	org, err := s.organizations.GetByID(ctx, target.OrganizationID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	now := time.Now().UTC()
	if org.Expired(now) {
		return nil, apperr.ErrAccessExpired
	}
	if !org.Active(now) {
		return nil, apperr.ErrForbidden
	}
	if !target.Provisioned() {
		return nil, apperr.ErrSubscriptionNotReady
	}
	return org, nil
}

func welcomeKey(target *User) string {
	return fmt.Sprintf("welcome:%s:%d", target.ID, target.UpdatedAt.UnixMilli())
}

func (s *Service) UserProvisioned(ctx context.Context, id string) error {
	target, err := s.store.GetByID(ctx, id)
	if err != nil {
		return err
	}

	if target.Role != RoleUser || target.WelcomeSentAt != nil {
		return nil
	}
	if target.Status != StatusActive {
		return nil
	}

	org, err := s.organizations.GetByID(ctx, target.OrganizationID)
	if err != nil {
		return err
	}
	return s.sendSubscription(ctx, target, org.Name, welcomeKey(target))
}

func (s *Service) SubscriptionURL(target *User) string {
	if target.SubToken == "" {
		return ""
	}
	return strings.TrimRight(s.cfg.SubscriptionURL, "/") + "/s/" + target.SubToken
}

func (s *Service) RecountSeats(ctx context.Context) error {
	orgs, err := s.organizations.ListActive(ctx)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for i := range orgs {
		was := orgs[i].SeatsUsed

		count, err := s.store.CountActive(ctx, orgs[i].ID)
		if err != nil {
			return err
		}
		if int(count) == was {
			continue
		}

		fixed, err := s.organizations.FixSeatsUsed(ctx, orgs[i].ID, was, int(count), now)
		if err != nil {
			return err
		}
		if !fixed {
			continue
		}

		slog.Warn("seats counter drifted",
			"organization_id", orgs[i].ID, "was", was, "now", count)
	}
	return nil
}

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

const seatsRecountInterval = time.Hour

func (s *Service) fromSameOrganization(ctx context.Context, actor *User, id string) (*User, error) {
	target, err := s.store.GetByID(ctx, id)
	if err != nil {
		return nil, notFoundOr(err)
	}
	if target.OrganizationID != actor.OrganizationID {
		return nil, apperr.ErrNotFound
	}
	return target, nil
}

func (s *Service) releaseSeat(ctx context.Context, orgID string) {
	if err := s.organizations.ReleaseSeat(ctx, orgID, time.Now().UTC()); err != nil {
		slog.Error("release seat failed", "organization_id", orgID, "error", err)
	}
}

func (s *Service) sendInvite(ctx context.Context, target, inviter *User, organizationName string) error {
	panelURL, err := s.PanelURL(ctx, target.OrganizationID)
	if err != nil {
		return err
	}
	token, err := secret.Token()
	if err != nil {
		return err
	}

	now := time.Now().UTC()

	if err := s.store.DeleteInvites(ctx, target.ID); err != nil {
		return err
	}
	if err := s.store.CreateInvite(ctx, &Invite{
		ID:        storage.NewID(),
		UserID:    target.ID,
		TokenHash: secret.Hash(token),
		ExpiresAt: now.Add(s.cfg.InviteTTL),
		CreatedAt: now,
	}); err != nil {
		return err
	}

	body, err := RenderInviteEmail(InviteEmailData{
		InviterName:      inviter.Name,
		OrganizationName: organizationName,
		InviteURL:        panelURL + "?invite=" + url.QueryEscape(token),
		ExpiresInHours:   int(s.cfg.InviteTTL.Hours()),
		SupportEmail:     s.cfg.SupportEmail,
	})
	if err != nil {
		return err
	}

	s.sendAsync(mailer.Message{
		To:      target.Email,
		Subject: "Приглашение в организацию",
		HTML:    body,
	})
	return nil
}

func (s *Service) sendSubscription(ctx context.Context, target *User,
	organizationName, idempotencyKey string) error {

	body, err := RenderSubscriptionEmail(SubscriptionEmailData{
		Name:             target.Name,
		OrganizationName: organizationName,
		ConnectURL:       s.ConnectPageURL(target),
		SupportEmail:     s.cfg.SupportEmail,
	})
	if err != nil {
		return err
	}

	err = s.send(ctx, mailer.Message{
		To:             target.Email,
		Subject:        "Доступ к VPN компании",
		HTML:           body,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return err
	}
	return s.store.MarkWelcomeSent(ctx, target.ID, time.Now().UTC())
}

func requireVerifiedEmail(actor *User) error {
	if actor.EmailVerified {
		return nil
	}
	return apperr.ErrEmailNotVerified
}

func validateDeviceLimit(value int) (int, error) {
	if value < 1 || value > maxDeviceLimit {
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

func (s *Service) ChangeRole(ctx context.Context, actor *User, id string, role Role) (*User, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if actor.Role != RoleOwner {
		return nil, apperr.ErrForbidden
	}
	if role != RoleAdmin && role != RoleUser {
		return nil, apperr.Invalid("role must be admin or user")
	}

	target, err := s.fromSameOrganization(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if target.Role == RoleOwner {
		return nil, apperr.ErrForbidden
	}
	if target.Status == StatusRemoved {
		return nil, apperr.ErrNotFound
	}
	if target.Status == StatusSuspended {
		return nil, apperr.Invalid("unsuspend the user before changing the role")
	}
	if target.Role == role {
		return target, nil
	}

	org, err := s.organizations.GetByID(ctx, actor.OrganizationID)
	if err != nil {
		return nil, notFoundOr(err)
	}

	if role == RoleAdmin {
		return s.promote(ctx, actor, target, org.Name)
	}
	return s.demote(ctx, actor, target)
}

func (s *Service) promote(ctx context.Context, actor, target *User, organizationName string) (*User, error) {
	now := time.Now().UTC()

	if err := s.store.ChangeRole(ctx, target.ID, RoleAdmin, StatusInvited, nil, now); err != nil {
		return nil, notFoundOr(err)
	}

	target.Role = RoleAdmin
	target.Status = StatusInvited
	target.UpdatedAt = now

	if err := s.sendInvite(ctx, target, actor, organizationName); err != nil {
		slog.Error("invite email failed", "user_id", target.ID, "error", err)
	}

	s.record(ctx, actor, activity.ActionUserUpdated, activity.TypeUpdate,
		target.Email+": стал администратором")
	return target, nil
}

func (s *Service) demote(ctx context.Context, actor, target *User) (*User, error) {
	now := time.Now().UTC()

	clear := []string{"password_hash", "welcome_sent_at", "welcome_attempt_at"}
	if err := s.store.ChangeRole(ctx, target.ID, RoleUser, StatusActive, clear, now); err != nil {
		return nil, notFoundOr(err)
	}

	if err := s.store.DeleteInvites(ctx, target.ID); err != nil {
		slog.Error("delete invites failed", "user_id", target.ID, "error", err)
	}
	if err := s.sessions.DeleteByUser(ctx, target.ID); err != nil {
		slog.Error("delete sessions of demoted user failed", "user_id", target.ID, "error", err)
	}

	target.Role = RoleUser
	target.Status = StatusActive
	target.PasswordHash = ""
	target.WelcomeSentAt = nil
	target.UpdatedAt = now

	s.record(ctx, actor, activity.ActionUserUpdated, activity.TypeUpdate,
		target.Email+": стал сотрудником")
	return target, nil
}
