package activity

import "time"

type Type string

const (
	TypeCreate Type = "create"
	TypeUpdate Type = "update"
	TypeDelete Type = "delete"
)

func (t Type) Valid() bool {
	switch t {
	case TypeCreate, TypeUpdate, TypeDelete:
		return true
	}
	return false
}

const (
	ActionOrganizationCreated = "organization.created"
	ActionOrganizationRenamed = "organization.renamed"
	ActionInviteCreated       = "invite.created"
	ActionInviteRevoked       = "invite.revoked"
	ActionAdminJoined         = "admin.joined"
	ActionAdminPermissionsSet = "admin.permissions_updated"
	ActionAdminDeleted        = "admin.deleted"
)

type Actor struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type Entry struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"-"`
	Actor          Actor     `json:"actor"`
	Action         string    `json:"action"`
	Type           Type      `json:"type"`
	Target         string    `json:"target,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type ListParams struct {
	OrganizationID string
	Query          string
	Type           Type
	Page           int
	PerPage        int
}

type Page struct {
	Items      []Entry `json:"items"`
	Page       int     `json:"page"`
	PerPage    int     `json:"per_page"`
	Total      int64   `json:"total"`
	TotalPages int     `json:"total_pages"`
}
