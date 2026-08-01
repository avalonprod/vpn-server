package model

// Role — роль администратора внутри организации. Ролей всего две.
type Role string

const (
	// RoleOwner — владелец организации, создаёт её при регистрации.
	// Permissions у него нет: доступ ко всему, включая удаление организации.
	RoleOwner Role = "owner"
	// RoleAdmin — админ, доступы определяются списком Permissions.
	RoleAdmin Role = "admin"
)

func (r Role) Valid() bool {
	switch r {
	case RoleOwner, RoleAdmin:
		return true
	}
	return false
}

// Permission — доступ админа к разделу админ-панели.
type Permission string

const (
	PermissionManageUsers   Permission = "manage_users"
	PermissionManageServers Permission = "manage_servers"
	PermissionInviteAdmins  Permission = "invite_admins"
	PermissionDeleteAdmins  Permission = "delete_admins"
	PermissionManageBilling Permission = "manage_billing"
	// PermissionSuperAdmin даёт доступ ко всему, кроме удаления организации.
	PermissionSuperAdmin Permission = "super_admin"
)

// AllPermissions — полный список доступных разрешений.
func AllPermissions() []Permission {
	return []Permission{
		PermissionManageUsers,
		PermissionManageServers,
		PermissionInviteAdmins,
		PermissionDeleteAdmins,
		PermissionManageBilling,
		PermissionSuperAdmin,
	}
}

func (p Permission) Valid() bool {
	for _, known := range AllPermissions() {
		if p == known {
			return true
		}
	}
	return false
}

// NormalizePermissions убирает дубликаты и неизвестные разрешения.
func NormalizePermissions(in []Permission) []Permission {
	out := make([]Permission, 0, len(in))
	seen := make(map[Permission]struct{}, len(in))
	for _, p := range in {
		if !p.Valid() {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}
