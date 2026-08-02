package model

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// SelectedServer — локация, выбранная при регистрации.
// Цена копируется из каталога на момент регистрации.
type SelectedServer struct {
	Code     string  `bson:"code"     json:"code"`
	Name     string  `bson:"name"     json:"name"`
	City     string  `bson:"city"     json:"city"`
	Country  string  `bson:"country"  json:"country"`
	Price    float64 `bson:"price"    json:"price"`
	Currency string  `bson:"currency" json:"currency"`
}

// Organization — команда (тенант). Создаётся владельцем при регистрации.
type Organization struct {
	ID              bson.ObjectID    `bson:"_id,omitempty"     json:"id"`
	Name            string           `bson:"name"              json:"name"`
	Email           string           `bson:"email"             json:"email"`
	OwnerID         bson.ObjectID    `bson:"owner_id"          json:"owner_id"`
	TeamSize        int              `bson:"team_size"         json:"team_size"`
	SelectedServers []SelectedServer `bson:"selected_servers"  json:"selected_servers"`
	TotalAmount     float64          `bson:"total_amount"      json:"total_amount"`
	Currency        string           `bson:"currency"          json:"currency"`
	CreatedAt       time.Time        `bson:"created_at"        json:"created_at"`
	UpdatedAt       time.Time        `bson:"updated_at"        json:"updated_at"`
}
