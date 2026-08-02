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
	Description   string        `bson:"description"      json:"description"`
	City          string        `bson:"city"             json:"city"`
	Country       string        `bson:"country"          json:"country"`
	PricePerMonth float64       `bson:"price_per_month"  json:"price_per_month"`
	// Currency — код валюты цены (ISO 4217), например USD или KZT.
	// Если в документе не задан, подставляется валюта по умолчанию из конфига.
	Currency string `bson:"currency" json:"currency"`
	// Active — необязательное поле. Скрыть локацию можно, выставив false;
	// документы без этого поля считаются активными.
	Active    bool      `bson:"active"      json:"-"`
	CreatedAt time.Time `bson:"created_at"  json:"-"`
	UpdatedAt time.Time `bson:"updated_at"  json:"-"`
}
