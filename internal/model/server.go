package model

import "time"

type ServerStatus string

const (
	ServerStatusActive      ServerStatus = "active"
	ServerStatusDisabled    ServerStatus = "disabled"
	ServerStatusMaintenance ServerStatus = "maintenance"
)

func (s ServerStatus) Valid() bool {
	switch s {
	case ServerStatusActive, ServerStatusDisabled, ServerStatusMaintenance:
		return true
	}
	return false
}

type Server struct {
	ID             string       `json:"id"`
	OrganizationID string       `json:"organization_id"`
	Name           string       `json:"name"`
	Country        string       `json:"country"`
	City           string       `json:"city"`
	Host           string       `json:"host"`
	Port           int          `json:"port"`
	PublicKey      string       `json:"public_key"`
	Endpoint       string       `json:"endpoint"`
	Status         ServerStatus `json:"status"`
	MaxUsers       int          `json:"max_users"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
}
