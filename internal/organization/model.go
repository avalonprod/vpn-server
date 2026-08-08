package organization

import "time"

type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusClosed    Status = "closed"
)

func (s Status) Valid() bool {
	switch s {
	case StatusActive, StatusSuspended, StatusClosed:
		return true
	}
	return false
}

type Organization struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	OwnerID  string `json:"owner_id"`
	TeamSize int    `json:"team_size"`
	Status   Status `json:"status"`

	Locations []string `json:"locations"`

	SeatsLimit int `json:"seats_limit"`
	SeatsUsed  int `json:"seats_used"`

	TrafficLimitBytes int64      `json:"traffic_limit_bytes"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`

	SquadUUID string `json:"-"`

	Dirty   bool       `json:"-"`
	DirtyAt *time.Time `json:"-"`

	SyncError   string     `json:"-"`
	SyncErrorAt *time.Time `json:"-"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (o *Organization) Active(now time.Time) bool {
	if o.Status != StatusActive {
		return false
	}
	return o.ExpiresAt == nil || o.ExpiresAt.After(now)
}
