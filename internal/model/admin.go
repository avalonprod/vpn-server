package model

import "time"

type Admin struct {
	ID                  string       `json:"id"`
	OrganizationID      string       `json:"organization_id"`
	Name                string       `json:"name"`
	Email               string       `json:"email"`
	PasswordHash        string       `json:"-"`
	Role                Role         `json:"role"`
	Permissions         []Permission `json:"permissions"`
	AcceptedTerms       bool         `json:"accepted_terms"`
	EmailVerified       bool         `json:"email_verified"`
	ActivationTokenHash string       `json:"-"`
	ActivationExpiresAt time.Time    `json:"-"`
	ActivationSentAt    time.Time    `json:"-"`
	ActivatedAt         *time.Time   `json:"activated_at,omitempty"`
	CreatedAt           time.Time    `json:"created_at"`
	UpdatedAt           time.Time    `json:"updated_at"`
}

func (a *Admin) Can(p Permission) bool {
	if a.Role == RoleOwner {
		return true
	}
	for _, own := range a.Permissions {
		if own == p || own == PermissionSuperAdmin {
			return true
		}
	}
	return false
}

func (a *Admin) IsSuperAdmin() bool {
	return a.Role == RoleOwner || a.Can(PermissionSuperAdmin)
}

func (a *Admin) CanDeleteOrganization() bool {
	return a.Role == RoleOwner
}

func (a *Admin) HasPassword() bool {
	return a.PasswordHash != ""
}

func (a *Admin) EffectivePermissions() []Permission {
	if a.IsSuperAdmin() {
		return AllPermissions()
	}
	if a.Permissions == nil {
		return []Permission{}
	}
	return a.Permissions
}
