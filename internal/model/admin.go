package model

import (
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Admin — пользователь админ-панели.
type Admin struct {
	ID             bson.ObjectID `bson:"_id,omitempty"     json:"id"`
	OrganizationID bson.ObjectID `bson:"organization_id"   json:"organization_id"`
	Name           string        `bson:"name"              json:"name"`
	Email          string        `bson:"email"             json:"email"`
	PasswordHash   string        `bson:"password_hash"     json:"-"`
	Role           Role          `bson:"role"              json:"role"`
	Permissions    []Permission  `bson:"permissions"       json:"permissions"`
	AcceptedTerms  bool          `bson:"accepted_terms"    json:"accepted_terms"`

	// Активация почты.
	EmailVerified       bool      `bson:"email_verified"        json:"email_verified"`
	ActivationToken     string    `bson:"activation_token"      json:"-"`
	ActivationExpiresAt time.Time `bson:"activation_expires_at" json:"-"`
	// ActivationSentAt — когда последний раз отправляли письмо активации.
	// По нему считается пауза перед кнопкой «Отправить ещё раз».
	ActivationSentAt time.Time  `bson:"activation_sent_at"    json:"-"`
	ActivatedAt      *time.Time `bson:"activated_at"          json:"activated_at,omitempty"`

	CreatedAt time.Time `bson:"created_at"        json:"created_at"`
	UpdatedAt time.Time `bson:"updated_at"        json:"updated_at"`
}

// Can проверяет доступ. У владельца и супер-админа есть всё.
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

// IsSuperAdmin — владелец либо админ с разрешением super_admin.
func (a *Admin) IsSuperAdmin() bool {
	return a.Role == RoleOwner || a.Can(PermissionSuperAdmin)
}

// CanDeleteOrganization — только владелец.
func (a *Admin) CanDeleteOrganization() bool {
	return a.Role == RoleOwner
}

// EffectivePermissions — набор доступов с учётом роли.
func (a *Admin) EffectivePermissions() []Permission {
	if a.IsSuperAdmin() {
		return AllPermissions()
	}
	return a.Permissions
}
