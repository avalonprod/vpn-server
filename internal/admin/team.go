package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/activity"
	"github.com/spaceszone/vpn-server/internal/apperr"
	"github.com/spaceszone/vpn-server/internal/storage"
	"github.com/spaceszone/vpn-server/pkg/hasher"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

func (s *Service) List(ctx context.Context, actor *Admin) ([]Admin, error) {
	return s.store.ListByOrganization(ctx, actor.OrganizationID)
}

// CreateInvite не возвращает сам токен: ссылка уходит только письмом на
// указанный адрес. Иначе пригласивший мог бы принять приглашение сам и завести
// подтверждённый аккаунт на чужую почту.
func (s *Service) CreateInvite(ctx context.Context, actor *Admin, inp CreateInviteReq) (*Invite, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Can(PermissionInviteAdmins) {
		return nil, apperr.ErrForbidden
	}

	email := normalizeEmail(inp.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	if email == actor.Email {
		return nil, apperr.Invalid("you are already an admin of this organization")
	}

	permissions := NormalizePermissions(inp.Permissions)
	for _, p := range permissions {
		if !actor.Can(p) {
			return nil, apperr.ErrForbidden
		}
	}

	existing, err := s.store.GetByEmail(ctx, email)
	switch {
	case err == nil && existing.OrganizationID == actor.OrganizationID:
		return nil, apperr.ErrEmailExists
	case err != nil && !errors.Is(err, storage.ErrNotFound):
		return nil, err
	}

	token, err := secret.Token()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	invite := &Invite{
		ID:             storage.NewID(),
		OrganizationID: actor.OrganizationID,
		Email:          email,
		Permissions:    permissions,
		TokenHash:      secret.Hash(token),
		InvitedBy:      actor.ID,
		ExpiresAt:      now.Add(s.cfg.InviteTTL),
		CreatedAt:      now,
	}
	if err := s.store.CreateInvite(ctx, invite); err != nil {
		return nil, err
	}

	organizationName := ""
	if org, err := s.organizations.GetByID(ctx, actor.OrganizationID); err == nil {
		organizationName = org.Name
	}
	s.sendInviteEmail(invite, actor.Name, organizationName, token)
	s.record(ctx, actor, activity.ActionInviteCreated, activity.TypeCreate, invite.Email)

	return invite, nil
}

func (s *Service) ListInvites(ctx context.Context, actor *Admin) ([]Invite, error) {
	if !actor.Can(PermissionInviteAdmins) {
		return nil, apperr.ErrForbidden
	}
	return s.store.ListInvites(ctx, actor.OrganizationID)
}

func (s *Service) RevokeInvite(ctx context.Context, actor *Admin, inviteID string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Can(PermissionInviteAdmins) {
		return apperr.ErrForbidden
	}

	invite, err := s.store.DeleteInvite(ctx, actor.OrganizationID, inviteID)
	if err != nil {
		return notFoundOr(err)
	}

	s.record(ctx, actor, activity.ActionInviteRevoked, activity.TypeDelete, invite.Email)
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

	info := InviteInfo{
		Email:     invite.Email,
		ExpiresAt: invite.ExpiresAt,
	}
	if org, err := s.organizations.GetByID(ctx, invite.OrganizationID); err == nil {
		info.OrganizationName = org.Name
	}
	return info, nil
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

	passwordHash, err := hasher.Hash(inp.Password)
	if err != nil {
		return err
	}

	account := &Admin{
		ID:                storage.NewID(),
		OrganizationID:    invite.OrganizationID,
		Name:              name,
		Email:             invite.Email,
		PasswordHash:      passwordHash,
		Role:              RoleAdmin,
		Permissions:       invite.Permissions,
		AcceptedTerms:     true,
		EmailVerified:     true,
		VerifiedAt:        &now,
		PasswordChangedAt: now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.store.Create(ctx, account); err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			if taken, e := s.store.GetByEmail(ctx, invite.Email); e == nil && taken.OrganizationID == invite.OrganizationID {
				return apperr.ErrInviteInvalid
			}
			return apperr.ErrEmailTaken
		}
		return err
	}

	if _, err := s.store.DeleteInvite(ctx, invite.OrganizationID, invite.ID); err != nil {
		slog.Error("consume invite failed", "invite", invite.ID, "error", err)
	}

	s.record(ctx, account, activity.ActionAdminJoined, activity.TypeCreate, account.Email)
	return nil
}

func (s *Service) UpdatePermissions(ctx context.Context, actor *Admin, adminID string, inp UpdatePermissionsReq) (*Admin, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.IsSuperAdmin() {
		return nil, apperr.ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, adminID)
	if err != nil {
		return nil, err
	}
	if target.Role == RoleOwner {
		return nil, apperr.ErrForbidden
	}
	if target.ID == actor.ID {
		return nil, apperr.Invalid("cannot change your own permissions")
	}

	permissions := NormalizePermissions(inp.Permissions)
	now := time.Now().UTC()

	if err := s.store.UpdatePermissions(ctx, target.ID, permissions, now); err != nil {
		return nil, notFoundOr(err)
	}

	target.Permissions = permissions
	target.UpdatedAt = now

	s.record(ctx, actor, activity.ActionAdminPermissionsSet, activity.TypeUpdate, target.Email)
	return target, nil
}

func (s *Service) Delete(ctx context.Context, actor *Admin, adminID string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Can(PermissionDeleteAdmins) {
		return apperr.ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, adminID)
	if err != nil {
		return err
	}
	if target.Role == RoleOwner {
		return apperr.ErrForbidden
	}
	if target.ID == actor.ID {
		return apperr.Invalid("cannot delete yourself")
	}

	if err := s.store.Delete(ctx, target.ID); err != nil {
		return notFoundOr(err)
	}
	if err := s.sessions.DeleteByAdmin(ctx, target.ID); err != nil {
		slog.Error("delete sessions of removed admin failed", "admin_id", target.ID, "error", err)
	}

	s.record(ctx, actor, activity.ActionAdminDeleted, activity.TypeDelete, target.Email)
	return nil
}

func (s *Service) fromSameOrganization(ctx context.Context, actor *Admin, adminID string) (*Admin, error) {
	target, err := s.store.GetByID(ctx, adminID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	if target.OrganizationID != actor.OrganizationID {
		return nil, apperr.ErrNotFound
	}
	return target, nil
}

func (s *Service) sendInviteEmail(invite *Invite, inviterName, organizationName, token string) {
	body, err := RenderInviteEmail(InviteEmailData{
		InviterName:      inviterName,
		OrganizationName: organizationName,
		InviteURL:        s.cfg.FrontendURL + "?invite=" + url.QueryEscape(token),
		ExpiresInHours:   int(s.cfg.InviteTTL.Hours()),
		SupportEmail:     s.cfg.SupportEmail,
	})
	if err != nil {
		slog.Error("render invite email failed", "email", invite.Email, "error", err)
		return
	}

	s.background.Add(1)
	go func() {
		defer s.background.Done()

		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()

		if err := s.mailer.Send(ctx, invite.Email, "Приглашение в админ-панель", body); err != nil {
			slog.Error("invite email failed", "email", invite.Email, "error", err)
		}
	}()
}

func requireVerifiedEmail(actor *Admin) error {
	if actor.EmailVerified {
		return nil
	}
	return apperr.ErrEmailNotVerified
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
