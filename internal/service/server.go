package service

import (
	"net"
	"strconv"
	"strings"
	"time"

	"context"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

const (
	defaultServerPort = 51820
	maxServerUsers    = 1000000
)

type ServerService struct {
	store *store.Store
}

type CreateServerInput struct {
	Name      string             `json:"name"`
	Country   string             `json:"country"`
	City      string             `json:"city"`
	Host      string             `json:"host"`
	Port      int                `json:"port"`
	PublicKey string             `json:"public_key"`
	Endpoint  string             `json:"endpoint"`
	Status    model.ServerStatus `json:"status"`
	MaxUsers  int                `json:"max_users"`
}

type UpdateServerInput struct {
	Name      *string             `json:"name"`
	Country   *string             `json:"country"`
	City      *string             `json:"city"`
	Host      *string             `json:"host"`
	Port      *int                `json:"port"`
	PublicKey *string             `json:"public_key"`
	Endpoint  *string             `json:"endpoint"`
	Status    *model.ServerStatus `json:"status"`
	MaxUsers  *int                `json:"max_users"`
}

func (s *ServerService) List(ctx context.Context, actor *model.Admin) ([]model.Server, error) {
	if !actor.Can(model.PermissionManageServers) {
		return nil, ErrForbidden
	}
	return s.store.Servers.ListByOrganization(ctx, actor.OrganizationID)
}

func (s *ServerService) Get(ctx context.Context, actor *model.Admin, id string) (*model.Server, error) {
	if !actor.Can(model.PermissionManageServers) {
		return nil, ErrForbidden
	}

	srv, err := s.store.Servers.GetByID(ctx, actor.OrganizationID, id)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return srv, nil
}

func (s *ServerService) Create(ctx context.Context, actor *model.Admin, in CreateServerInput) (*model.Server, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Can(model.PermissionManageServers) {
		return nil, ErrForbidden
	}

	name, err := validateName(in.Name, "name")
	if err != nil {
		return nil, err
	}
	host, err := validateName(in.Host, "host")
	if err != nil {
		return nil, err
	}

	port := in.Port
	if port == 0 {
		port = defaultServerPort
	}
	if err := validatePort(port); err != nil {
		return nil, err
	}

	status := in.Status
	if status == "" {
		status = model.ServerStatusActive
	}
	if !status.Valid() {
		return nil, invalid("status must be one of: active, disabled, maintenance")
	}
	if err := validateMaxUsers(in.MaxUsers); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	srv := &model.Server{
		ID:             store.NewID(),
		OrganizationID: actor.OrganizationID,
		Name:           name,
		Country:        strings.TrimSpace(in.Country),
		City:           strings.TrimSpace(in.City),
		Host:           host,
		Port:           port,
		PublicKey:      strings.TrimSpace(in.PublicKey),
		Endpoint:       strings.TrimSpace(in.Endpoint),
		Status:         status,
		MaxUsers:       in.MaxUsers,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if srv.Endpoint == "" {
		srv.Endpoint = net.JoinHostPort(host, strconv.Itoa(port))
	}

	if err := s.store.Servers.Create(ctx, srv); err != nil {
		return nil, notFoundOr(err)
	}
	return srv, nil
}

func (s *ServerService) Update(ctx context.Context, actor *model.Admin, id string, in UpdateServerInput) (*model.Server, error) {
	if err := requireVerifiedEmail(actor); err != nil {
		return nil, err
	}
	if !actor.Can(model.PermissionManageServers) {
		return nil, ErrForbidden
	}

	upd := store.ServerUpdate{
		PublicKey: trimmed(in.PublicKey),
		Endpoint:  trimmed(in.Endpoint),
		Country:   trimmed(in.Country),
		City:      trimmed(in.City),
		UpdatedAt: time.Now().UTC(),
	}

	if in.Name != nil {
		name, err := validateName(*in.Name, "name")
		if err != nil {
			return nil, err
		}
		upd.Name = &name
	}
	if in.Host != nil {
		host, err := validateName(*in.Host, "host")
		if err != nil {
			return nil, err
		}
		upd.Host = &host
	}
	if in.Port != nil {
		if err := validatePort(*in.Port); err != nil {
			return nil, err
		}
		upd.Port = in.Port
	}
	if in.Status != nil {
		if !in.Status.Valid() {
			return nil, invalid("status must be one of: active, disabled, maintenance")
		}
		upd.Status = in.Status
	}
	if in.MaxUsers != nil {
		if err := validateMaxUsers(*in.MaxUsers); err != nil {
			return nil, err
		}
		upd.MaxUsers = in.MaxUsers
	}

	if err := s.store.Servers.Update(ctx, actor.OrganizationID, id, upd); err != nil {
		return nil, notFoundOr(err)
	}

	srv, err := s.store.Servers.GetByID(ctx, actor.OrganizationID, id)
	if err != nil {
		return nil, notFoundOr(err)
	}
	return srv, nil
}

func (s *ServerService) Delete(ctx context.Context, actor *model.Admin, id string) error {
	if err := requireVerifiedEmail(actor); err != nil {
		return err
	}
	if !actor.Can(model.PermissionManageServers) {
		return ErrForbidden
	}
	if err := s.store.Servers.Delete(ctx, actor.OrganizationID, id); err != nil {
		return notFoundOr(err)
	}
	return nil
}

func validatePort(port int) error {
	if port < 1 || port > 65535 {
		return invalid("port must be between 1 and 65535")
	}
	return nil
}

func validateMaxUsers(maxUsers int) error {
	if maxUsers < 0 || maxUsers > maxServerUsers {
		return invalid("max_users must be between 0 and %d", maxServerUsers)
	}
	return nil
}

func trimmed(value *string) *string {
	if value == nil {
		return nil
	}
	out := strings.TrimSpace(*value)
	return &out
}
