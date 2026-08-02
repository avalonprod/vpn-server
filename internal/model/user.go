package model

import "time"

type WireGuardConfig struct {
	PrivateKey string `json:"private_key"`
	PublicKey  string `json:"public_key"`
	Address    string `json:"address"`
	DNS        string `json:"dns"`
	AllowedIPs string `json:"allowed_ips"`
}

type User struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"organization_id"`
	Name           string          `json:"name"`
	Email          string          `json:"email"`
	Config         WireGuardConfig `json:"config"`
	ServerIDs      []string        `json:"server_ids"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}
