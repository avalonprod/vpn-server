package model

import "time"

type Invite struct {
	ID             string       `json:"id"`
	OrganizationID string       `json:"organization_id"`
	Email          string       `json:"email"`
	Name           string       `json:"name"`
	Permissions    []Permission `json:"permissions"`
	TokenHash      string       `json:"-"`
	InvitedBy      string       `json:"invited_by"`
	ExpiresAt      time.Time    `json:"expires_at"`
	AcceptedAt     *time.Time   `json:"accepted_at,omitempty"`
	CreatedAt      time.Time    `json:"created_at"`
}

func (i *Invite) Accepted() bool { return i.AcceptedAt != nil }

func (i *Invite) Expired(now time.Time) bool { return now.After(i.ExpiresAt) }
