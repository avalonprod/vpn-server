package service

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/spaceszone/vpn-server/internal/model"
	"github.com/spaceszone/vpn-server/internal/store"
)

// ServerService — управление VPN-серверами организации.
type ServerService struct {
	store *store.Store
}

// CreateServerInput — добавление сервера.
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

// UpdateServerInput — обновление сервера, все поля опциональны.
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

func (s *ServerService) Get(ctx context.Context, actor *model.Admin, id bson.ObjectID) (*model.Server, error) {
	if !actor.Can(model.PermissionManageServers) {
		return nil, ErrForbidden
	}

	srv, err := s.store.Servers.GetByID(ctx, actor.OrganizationID, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	return srv, err
}

func (s *ServerService) Create(ctx context.Context, actor *model.Admin, in CreateServerInput) (*model.Server, error) {
	if !actor.Can(model.PermissionManageServers) {
		return nil, ErrForbidden
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, invalid("name is required")
	}
	host := strings.TrimSpace(in.Host)
	if host == "" {
		return nil, invalid("host is required")
	}
	port := in.Port
	if port == 0 {
		port = 51820
	}
	if port < 1 || port > 65535 {
		return nil, invalid("port must be between 1 and 65535")
	}

	status := in.Status
	if status == "" {
		status = model.ServerStatusActive
	}
	if !status.Valid() {
		return nil, invalid("status must be one of: active, disabled, maintenance")
	}

	now := time.Now().UTC()
	srv := &model.Server{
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
		return nil, err
	}
	return srv, nil
}

func (s *ServerService) Update(ctx context.Context, actor *model.Admin, id bson.ObjectID, in UpdateServerInput) (*model.Server, error) {
	if !actor.Can(model.PermissionManageServers) {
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
	if in.Country != nil {
		set["country"] = strings.TrimSpace(*in.Country)
	}
	if in.City != nil {
		set["city"] = strings.TrimSpace(*in.City)
	}
	if in.Host != nil {
		host := strings.TrimSpace(*in.Host)
		if host == "" {
			return nil, invalid("host cannot be empty")
		}
		set["host"] = host
	}
	if in.Port != nil {
		if *in.Port < 1 || *in.Port > 65535 {
			return nil, invalid("port must be between 1 and 65535")
		}
		set["port"] = *in.Port
	}
	if in.PublicKey != nil {
		set["public_key"] = strings.TrimSpace(*in.PublicKey)
	}
	if in.Endpoint != nil {
		set["endpoint"] = strings.TrimSpace(*in.Endpoint)
	}
	if in.Status != nil {
		if !in.Status.Valid() {
			return nil, invalid("status must be one of: active, disabled, maintenance")
		}
		set["status"] = *in.Status
	}
	if in.MaxUsers != nil {
		if *in.MaxUsers < 0 {
			return nil, invalid("max_users cannot be negative")
		}
		set["max_users"] = *in.MaxUsers
	}

	if err := s.store.Servers.Update(ctx, actor.OrganizationID, id, set); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	return s.store.Servers.GetByID(ctx, actor.OrganizationID, id)
}

func (s *ServerService) Delete(ctx context.Context, actor *model.Admin, id bson.ObjectID) error {
	if !actor.Can(model.PermissionManageServers) {
		return ErrForbidden
	}
	if err := s.store.Servers.Delete(ctx, actor.OrganizationID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}
