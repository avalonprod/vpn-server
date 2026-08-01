package model

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// WireGuardConfig — простой конфиг подключения пользователя.
type WireGuardConfig struct {
	PrivateKey string `bson:"private_key" json:"private_key"`
	PublicKey  string `bson:"public_key"  json:"public_key"`
	Address    string `bson:"address"     json:"address"`
	DNS        string `bson:"dns"         json:"dns"`
	AllowedIPs string `bson:"allowed_ips" json:"allowed_ips"`
}

// User — конечный пользователь VPN внутри организации.
type User struct {
	ID             bson.ObjectID   `bson:"_id,omitempty"     json:"id"`
	OrganizationID bson.ObjectID   `bson:"organization_id"   json:"organization_id"`
	Name           string          `bson:"name"              json:"name"`
	Email          string          `bson:"email"             json:"email"`
	Config         WireGuardConfig `bson:"config"            json:"config"`
	// ServerIDs — серверы, доступные этому пользователю.
	ServerIDs []bson.ObjectID `bson:"server_ids"        json:"server_ids"`
	CreatedAt time.Time       `bson:"created_at"        json:"created_at"`
	UpdatedAt time.Time       `bson:"updated_at"        json:"updated_at"`
}
