package model

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// ServerLocation — локация из каталога, доступная для выбора при регистрации.
// Хранится в коллекции locations.
type ServerLocation struct {
	ID            bson.ObjectID `bson:"_id,omitempty"    json:"id"`
	Code          string        `bson:"code"             json:"code"`
	Name          string        `bson:"name"             json:"name"`
	City          string        `bson:"city"             json:"city"`
	Country       string        `bson:"country"          json:"country"`
	PricePerMonth float64       `bson:"price_per_month"  json:"price_per_month"`
	// Active — скрытые локации не показываются и не выбираются при регистрации.
	Active    bool      `bson:"active"      json:"-"`
	CreatedAt time.Time `bson:"created_at"  json:"-"`
	UpdatedAt time.Time `bson:"updated_at"  json:"-"`
}

// DefaultServerLocations — стартовый каталог. Записывается в базу при первом
// запуске, если коллекция пустая. Дальше каталог живёт в базе.
func DefaultServerLocations() []ServerLocation {
	return []ServerLocation{
		{Code: "almaty", Name: "Алматы", City: "Almaty", Country: "Kazakhstan", PricePerMonth: 5, Active: true},
		{Code: "frankfurt", Name: "Франкфурт", City: "Frankfurt", Country: "Germany", PricePerMonth: 7, Active: true},
		{Code: "amsterdam", Name: "Амстердам", City: "Amsterdam", Country: "Netherlands", PricePerMonth: 7, Active: true},
		{Code: "warsaw", Name: "Варшава", City: "Warsaw", Country: "Poland", PricePerMonth: 6, Active: true},
		{Code: "istanbul", Name: "Стамбул", City: "Istanbul", Country: "Turkey", PricePerMonth: 6, Active: true},
		{Code: "dubai", Name: "Дубай", City: "Dubai", Country: "UAE", PricePerMonth: 9, Active: true},
		{Code: "singapore", Name: "Сингапур", City: "Singapore", Country: "Singapore", PricePerMonth: 9, Active: true},
	}
}
