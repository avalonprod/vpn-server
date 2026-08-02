package model

import "time"

type SelectedServer struct {
	Code     string  `json:"code"`
	Name     string  `json:"name"`
	City     string  `json:"city"`
	Country  string  `json:"country"`
	Price    float64 `json:"price"`
	Currency string  `json:"currency"`
}

type Organization struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Email           string           `json:"email"`
	OwnerID         string           `json:"owner_id"`
	TeamSize        int              `json:"team_size"`
	SelectedServers []SelectedServer `json:"selected_servers"`
	TotalAmount     float64          `json:"total_amount"`
	Currency        string           `json:"currency"`
	CreatedAt       time.Time        `json:"created_at"`
	UpdatedAt       time.Time        `json:"updated_at"`
}
