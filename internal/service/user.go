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

// UserService — управление пользователями VPN.
type UserService struct {
	store *store.Store
}

// CreateUserInput — создание пользователя.
type CreateUserInput struct {
	Name      string                 `json:"name"`
	Email     string                 `json:"email"`
	Config    *model.WireGuardConfig `json:"config"`
	ServerIDs []string               `json:"server_ids"`
}

// UpdateUserInput — обновление пользователя, все поля опциональны.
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

func (s *UserService) Get(ctx context.Context, actor *model.Admin, id bson.ObjectID) (*model.User, error) {
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}

	user, err := s.store.Users.GetByID(ctx, actor.OrganizationID, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	return user, err
}

func (s *UserService) Create(ctx context.Context, actor *model.Admin, in CreateUserInput) (*model.User, error) {
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, invalid("name is required")
	}
	email := normalizeEmail(in.Email)
	if err := validateEmail(email); err != nil {
		return nil, err
	}

	serverIDs, err := s.parseServerIDs(ctx, actor, in.ServerIDs)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	user := &model.User{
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
		if errors.Is(err, store.ErrEmailExists) {
			return nil, ErrEmailExists
		}
		return nil, err
	}
	return user, nil
}

func (s *UserService) Update(ctx context.Context, actor *model.Admin, id bson.ObjectID, in UpdateUserInput) (*model.User, error) {
	if !actor.Can(model.PermissionManageUsers) {
		return nil, ErrForbidden
	}

	set := bson.M{"updated_at": time.Now().UTC()}

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, invalid("name cannot be empty")
		}
		set["name"] = name
	}
	if in.Email != nil {
		email := normalizeEmail(*in.Email)
		if err := validateEmail(email); err != nil {
			return nil, err
		}
		set["email"] = email
	}
	if in.Config != nil {
		set["config"] = *in.Config
	}
	if in.ServerIDs != nil {
		serverIDs, err := s.parseServerIDs(ctx, actor, *in.ServerIDs)
		if err != nil {
			return nil, err
		}
		set["server_ids"] = serverIDs
	}

	if err := s.store.Users.Update(ctx, actor.OrganizationID, id, set); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		if errors.Is(err, store.ErrEmailExists) {
			return nil, ErrEmailExists
		}
		return nil, err
	}

	return s.store.Users.GetByID(ctx, actor.OrganizationID, id)
}

func (s *UserService) Delete(ctx context.Context, actor *model.Admin, id bson.ObjectID) error {
	if !actor.Can(model.PermissionManageUsers) {
		return ErrForbidden
	}
	if err := s.store.Users.Delete(ctx, actor.OrganizationID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// parseServerIDs проверяет, что все серверы принадлежат организации.
func (s *UserService) parseServerIDs(ctx context.Context, actor *model.Admin, raw []string) ([]bson.ObjectID, error) {
	ids := make([]bson.ObjectID, 0, len(raw))
	seen := make(map[bson.ObjectID]struct{}, len(raw))
	for _, item := range raw {
		id, err := bson.ObjectIDFromHex(item)
		if err != nil {
			return nil, invalid("server_ids contains invalid id: %s", item)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return ids, nil
	}

	count, err := s.store.Servers.CountByIDs(ctx, actor.OrganizationID, ids)
	if err != nil {
		return nil, err
	}
	if int(count) != len(ids) {
		return nil, invalid("some servers do not exist in this organization")
	}
	return ids, nil
}
