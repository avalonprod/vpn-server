package organization

import "time"

type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusClosed    Status = "closed"
)

type Organization struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	OwnerID  string `json:"owner_id"`
	TeamSize int    `json:"team_size"`
	Status   Status `json:"status"`

	SeatsLimit int `json:"seats_limit"`
	SeatsUsed  int `json:"seats_used"`

	TrafficLimitBytes int64      `json:"traffic_limit_bytes"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`

	UTM            *UTM      `json:"-"`
	LeadRecipients []int64   `json:"-"`
	Branding       *Branding `json:"-"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type UTM struct {
	Source   string
	Medium   string
	Campaign string
	Term     string
	Content  string
}

type Entitlement struct {
	Enabled      bool
	TrafficLimit int64
}

func (o *Organization) Entitlement(now time.Time) Entitlement {
	return Entitlement{
		Enabled:      o.Active(now),
		TrafficLimit: o.TrafficLimitBytes,
	}
}

func (o *Organization) Expired(now time.Time) bool {
	return o.Status == StatusActive && !o.Active(now)
}

func (o *Organization) Active(now time.Time) bool {
	if o.Status != StatusActive {
		return false
	}
	return o.ExpiresAt == nil || o.ExpiresAt.After(now)
}
