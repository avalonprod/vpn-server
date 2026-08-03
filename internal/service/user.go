package service

import (
	"context"
	"errors"
	"time"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

const maxUserServers = 100

type UserService struct {
	store *store.Store
}

type CreateUserInput struct {
	Name      string                 `json:"name"`
	Email     string                 `json:"email"`
	Config    *model.WireGuardConfig `json:"config"`
	ServerIDs []string               `json:"server_ids"`
}

type UpdateUserInput struct {
	Name      *string                `json:"name"`
	Email     *string                `json:"email"`
	Config    *model.WireGuardConfig `json:"config"`
	ServerIDs *[]string              `json:"server_ids"`
}

func (s *UserService) List(ctx context.Context, actor *model.Admin) ([]model.User, error) {
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}
	return s.store.Users.ListByOrganization(ctx, actor.OrganizationID)
}

func (s *UserService) Get(ctx context.Context, actor *model.Admin, id string) (*model.User, error) {
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}

	user, err := s.store.Users.GetByID(ctx, actor.OrganizationID, id)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return user, nil
}

func (s *UserService) Create(ctx context.Context, actor *model.Admin, in CreateUserInput) (*model.User, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}

	name, err := validateName(in.Name, "name")
	if err != nil {
		return nil, err
	}
	email := normalizeEmail(in.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}

	serverIDs, err := s.checkServers(ctx, actor.OrganizationID, in.ServerIDs)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	user := &model.User{
		ID:             store.NewID(),
		OrganizationID: actor.OrganizationID,
		Name:           name,
		Email:          email,
		ServerIDs:      serverIDs,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if in.Config != nil {
		user.Config = *in.Config
	}

	if err := s.store.Users.Create(ctx, user); err != nil {
		return nil, notFoundOr(err)
	}
	return user, nil
}

func (s *UserService) Update(ctx context.Context, actor *model.Admin, id string, in UpdateUserInput) (*model.User, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}

	upd := store.UserUpdate{Config: in.Config, UpdatedAt: time.Now().UTC()}

	if in.Name != nil {
		name, err := validateName(*in.Name, "name")
		if err != nil {
			return nil, err
		}
		upd.Name = &name
	}
	if in.Email != nil {
		email := normalizeEmail(*in.Email)
		if err := validateEmail(email); err != nil {
			return nil, err
		}
		upd.Email = &email
	}
	if in.ServerIDs != nil {
		serverIDs, err := s.checkServers(ctx, actor.OrganizationID, *in.ServerIDs)
		if err != nil {
			return nil, err
		}
		upd.ServerIDs = &serverIDs
	}

	if err := s.store.Users.Update(ctx, actor.OrganizationID, id, upd); err != nil {
		return nil, notFoundOr(err)
	}

	user, err := s.store.Users.GetByID(ctx, actor.OrganizationID, id)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return user, nil
}

func (s *UserService) Delete(ctx context.Context, actor *model.Admin, id string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Can(model.PermissionManageUsers) {
		return ErrForbidden
	}
	if err := s.store.Users.Delete(ctx, actor.OrganizationID, id); err != nil {
		return notFoundOr(err)
	}
	return nil
}

func (s *UserService) checkServers(ctx context.Context, orgID string, raw []string) ([]string, error) {
	if len(raw) > maxUserServers {
		return nil, invalid("server_ids must contain at most %d servers", maxUserServers)
	}

	ids := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))

	for _, id := range raw {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return ids, nil
	}

	count, err := s.store.Servers.CountByIDs(ctx, orgID, ids)
	if err != nil {
		if errors.Is(err, store.ErrInvalidID) {
			return nil, invalid("server_ids contains an invalid id")
		}
		return nil, err
	}
	if int(count) != len(ids) {
		return nil, invalid("some servers do not exist in this organization")
	}
	return ids, nil
}
