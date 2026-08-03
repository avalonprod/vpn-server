package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
	"github.com/spaceszone/vpn-server/pkg/secret"
)

type AdminService struct {
	store *store.Store
	cfg   Config
}

type CreateInviteInput struct {
	Email       string             `json:"email"`
	Name        string             `json:"name"`
	Permissions []model.Permission `json:"permissions"`
}

type InviteResult struct {
	Invite *model.Invite `json:"invite"`
	Token  string        `json:"token"`
}

type UpdatePermissionsInput struct {
	Permissions []model.Permission `json:"permissions"`
}

func (s *AdminService) List(ctx context.Context, actor *model.Admin) ([]model.Admin, error) {
	return s.store.Admins.ListByOrganization(ctx, actor.OrganizationID)
}

func (s *AdminService) CreateInvite(ctx context.Context, actor *model.Admin, in CreateInviteInput) (*InviteResult, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Can(model.PermissionInviteAdmins) {
		return nil, ErrForbidden
	}

	email := normalizeEmail(in.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}
	if email == actor.Email {
		return nil, invalid("you are already an admin of this organization")
	}

	name := strings.TrimSpace(in.Name)
	if len(name) > 200 {
		return nil, invalid("name is too long")
	}

	permissions := model.NormalizePermissions(in.Permissions)
	for _, p := range permissions {
		if !actor.Can(p) {
			return nil, ErrForbidden
		}
	}

	if _, err := s.store.Admins.GetByEmail(ctx, email); err == nil {
		return nil, ErrEmailExists
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	token, err := secret.Token()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	invite := &model.Invite{
		ID:             store.NewID(),
		OrganizationID: actor.OrganizationID,
		Email:          email,
		Name:           name,
		Permissions:    permissions,
		TokenHash:      secret.Hash(token),
		InvitedBy:      actor.ID,
		ExpiresAt:      now.Add(s.cfg.InviteTTL),
		CreatedAt:      now,
	}
	if err := s.store.Invites.Create(ctx, invite); err != nil {
		return nil, err
	}

	return &InviteResult{Invite: invite, Token: token}, nil
}

func (s *AdminService) ListInvites(ctx context.Context, actor *model.Admin) ([]model.Invite, error) {
	if !actor.Can(model.PermissionInviteAdmins) {
		return nil, ErrForbidden
	}
	return s.store.Invites.ListByOrganization(ctx, actor.OrganizationID)
}

func (s *AdminService) RevokeInvite(ctx context.Context, actor *model.Admin, inviteID string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Can(model.PermissionInviteAdmins) {
		return ErrForbidden
	}

	invite, err := s.store.Invites.GetByID(ctx, inviteID)
	if err != nil {
		return notFoundOr(err)
	}
	if invite.OrganizationID != actor.OrganizationID {
		return ErrNotFound
	}

	if err := s.store.Invites.Delete(ctx, inviteID); err != nil {
		return notFoundOr(err)
	}
	return nil
}

func (s *AdminService) UpdatePermissions(ctx context.Context, actor *model.Admin, adminID string, in UpdatePermissionsInput) (*model.Admin, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.IsSuperAdmin() {
		return nil, ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, adminID)
	if err != nil {
		return nil, err
	}
	if target.Role == model.RoleOwner {
		return nil, ErrForbidden
	}
	if target.ID == actor.ID {
		return nil, invalid("cannot change your own permissions")
	}

	permissions := model.NormalizePermissions(in.Permissions)
	now := time.Now().UTC()

	if err := s.store.Admins.UpdatePermissions(ctx, target.ID, permissions, now); err != nil {
		return nil, notFoundOr(err)
	}

	target.Permissions = permissions
	target.UpdatedAt = now
	return target, nil
}

func (s *AdminService) Delete(ctx context.Context, actor *model.Admin, adminID string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Can(model.PermissionDeleteAdmins) {
		return ErrForbidden
	}

	target, err := s.fromSameOrganization(ctx, actor, adminID)
	if err != nil {
		return err
	}
	if target.Role == model.RoleOwner {
		return ErrForbidden
	}
	if target.ID == actor.ID {
		return invalid("cannot delete yourself")
	}

	if err := s.store.Admins.Delete(ctx, target.ID); err != nil {
		return notFoundOr(err)
	}
	return nil
}

func (s *AdminService) fromSameOrganization(ctx context.Context, actor *model.Admin, adminID string) (*model.Admin, error) {
	target, err := s.store.Admins.GetByID(ctx, adminID)
	if err != nil {
		return nil, notFoundOr(err)
	}
	if target.OrganizationID != actor.OrganizationID {
		return nil, ErrNotFound
	}
	return target, nil
}

func notFoundOr(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrInvalidID):
		return ErrNotFound
	case errors.Is(err, store.ErrEmailExists):
		return ErrEmailExists
	default:
		return err
	}
}
