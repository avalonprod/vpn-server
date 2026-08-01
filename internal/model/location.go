package model

// ServerLocation — локация из каталога, доступная для выбора при регистрации.
type ServerLocation struct {
	Code          string  `json:"code"`
	Name          string  `json:"name"`
	City          string  `json:"city"`
	Country       string  `json:"country"`
	PricePerMonth float64 `json:"price_per_month"`
}

// serverLocations — каталог локаций. Пока задан в коде, без базы.
var serverLocations = []ServerLocation{
	{Code: "almaty", Name: "Алматы", City: "Almaty", Country: "Kazakhstan", PricePerMonth: 5},
	{Code: "frankfurt", Name: "Франкфурт", City: "Frankfurt", Country: "Germany", PricePerMonth: 7},
	{Code: "amsterdam", Name: "Амстердам", City: "Amsterdam", Country: "Netherlands", PricePerMonth: 7},
	{Code: "warsaw", Name: "Варшава", City: "Warsaw", Country: "Poland", PricePerMonth: 6},
	{Code: "istanbul", Name: "Стамбул", City: "Istanbul", Country: "Turkey", PricePerMonth: 6},
	{Code: "dubai", Name: "Дубай", City: "Dubai", Country: "UAE", PricePerMonth: 9},
	{Code: "singapore", Name: "Сингапур", City: "Singapore", Country: "Singapore", PricePerMonth: 9},
}

// ServerLocations возвращает каталог доступных локаций.
func ServerLocations() []ServerLocation {
	out := make([]ServerLocation, len(serverLocations))
	copy(out, serverLocations)
	return out
}

// FindServerLocation ищет локацию по коду.
func FindServerLocation(code string) (ServerLocation, bool) {
	for _, l := range serverLocations {
		if l.Code == code {
			return l, true
		}
	}
	return ServerLocation{}, false
}
