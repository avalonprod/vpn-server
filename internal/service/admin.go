package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

// AdminService — управление админами организации и приглашениями.
type AdminService struct {
	store *store.Store
	cfg   Config
}

// List возвращает всех админов организации.
func (s *AdminService) List(ctx context.Context, actor *model.Admin) ([]model.Admin, error) {
	return s.store.Admins.ListByOrganization(ctx, actor.OrganizationID)
}

// CreateInviteInput — данные приглашения нового админа.
type CreateInviteInput struct {
	Email       string             `json:"email"`
	Name        string             `json:"name"`
	Permissions []model.Permission `json:"permissions"`
}

// InviteResult — созданное приглашение вместе с одноразовым токеном.
type InviteResult struct {
	Invite *model.Invite `json:"invite"`
	Token  string        `json:"token"`
}

// CreateInvite создаёт приглашение админа.
func (s *AdminService) CreateInvite(ctx context.Context, actor *model.Admin, in CreateInviteInput) (*InviteResult, error) {
	if !actor.Can(model.PermissionInviteAdmins) {
		return nil, ErrForbidden
	}

	email := normalizeEmail(in.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}

	// Нельзя выдать доступ, которого нет у самого приглашающего.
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

	token, err := randomToken()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	invite := &model.Invite{
		OrganizationID: actor.OrganizationID,
		Email:          email,
		Name:           strings.TrimSpace(in.Name),
		Permissions:    permissions,
		Token:          token,
		InvitedBy:      actor.ID,
		ExpiresAt:      now.Add(s.cfg.InviteTTL),
		CreatedAt:      now,
	}
	if err := s.store.Invites.Create(ctx, invite); err != nil {
		return nil, err
	}

	return &InviteResult{Invite: invite, Token: token}, nil
}

// ListInvites возвращает приглашения организации.
func (s *AdminService) ListInvites(ctx context.Context, actor *model.Admin) ([]model.Invite, error) {
	if !actor.Can(model.PermissionInviteAdmins) {
		return nil, ErrForbidden
	}
	return s.store.Invites.ListByOrganization(ctx, actor.OrganizationID)
}

// RevokeInvite удаляет неиспользованное приглашение.
func (s *AdminService) RevokeInvite(ctx context.Context, actor *model.Admin, inviteID bson.ObjectID) error {
	if !actor.Can(model.PermissionInviteAdmins) {
		return ErrForbidden
	}

	invite, err := s.store.Invites.GetByID(ctx, inviteID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if invite.OrganizationID != actor.OrganizationID {
		return ErrNotFound
	}

	return s.store.Invites.Delete(ctx, inviteID)
}

// UpdatePermissionsInput — изменение доступов админа.
type UpdatePermissionsInput struct {
	Permissions []model.Permission `json:"permissions"`
}

// UpdatePermissions меняет доступы админа.
// Доступно владельцу и супер-админу; владельца менять нельзя.
func (s *AdminService) UpdatePermissions(ctx context.Context, actor *model.Admin, adminID bson.ObjectID, in UpdatePermissionsInput) (*model.Admin, error) {
	if !actor.IsSuperAdmin() {
		return nil, ErrForbidden
	}

	target, err := s.getFromSameOrg(ctx, actor, adminID)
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
	set := bson.M{
		"permissions": permissions,
		"updated_at":  time.Now().UTC(),
	}
	if err := s.store.Admins.Update(ctx, adminID, set); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	target.Permissions = permissions
	target.UpdatedAt = set["updated_at"].(time.Time)
	return target, nil
}

// Delete удаляет админа. Нужен доступ delete_admins.
// Владельца удалить нельзя, себя — тоже.
func (s *AdminService) Delete(ctx context.Context, actor *model.Admin, adminID bson.ObjectID) error {
	if !actor.Can(model.PermissionDeleteAdmins) {
		return ErrForbidden
	}

	target, err := s.getFromSameOrg(ctx, actor, adminID)
	if err != nil {
		return err
	}
	if target.Role == model.RoleOwner {
		return ErrForbidden
	}
	if target.ID == actor.ID {
		return invalid("cannot delete yourself")
	}

	if err := s.store.Admins.Delete(ctx, adminID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func (s *AdminService) getFromSameOrg(ctx context.Context, actor *model.Admin, adminID bson.ObjectID) (*model.Admin, error) {
	target, err := s.store.Admins.GetByID(ctx, adminID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if target.OrganizationID != actor.OrganizationID {
		return nil, ErrNotFound
	}
	return target, nil
}
