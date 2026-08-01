package model

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ServerStatus — состояние VPN-сервера.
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

// Server — VPN-сервер организации.
type Server struct {
	ID             bson.ObjectID `bson:"_id,omitempty"     json:"id"`
	OrganizationID bson.ObjectID `bson:"organization_id"   json:"organization_id"`
	Name           string        `bson:"name"              json:"name"`
	Country        string        `bson:"country"           json:"country"`
	City           string        `bson:"city"              json:"city"`
	Host           string        `bson:"host"              json:"host"`
	Port           int           `bson:"port"              json:"port"`
	PublicKey      string        `bson:"public_key"        json:"public_key"`
	Endpoint       string        `bson:"endpoint"          json:"endpoint"`
	Status         ServerStatus  `bson:"status"            json:"status"`
	MaxUsers       int           `bson:"max_users"         json:"max_users"`
	CreatedAt      time.Time     `bson:"created_at"        json:"created_at"`
	UpdatedAt      time.Time     `bson:"updated_at"        json:"updated_at"`
}
