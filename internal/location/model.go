package location

type Location struct {
	ID            string  `json:"id"`
	Code          string  `json:"code"`
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	City          string  `json:"city"`
	Country       string  `json:"country"`
	PricePerMonth float64 `json:"price_per_month"`
	Currency      string  `json:"currency"`

	InboundTags []string `json:"-"`
}
