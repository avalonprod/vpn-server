package admin

type Role string

const (
	RoleOwner Role = "owner"
	RoleAdmin Role = "admin"
)

type Permission string

const (
	PermissionManageUsers   Permission = "manage_users"
	PermissionManageServers Permission = "manage_servers"
	PermissionInviteAdmins  Permission = "invite_admins"
	PermissionDeleteAdmins  Permission = "delete_admins"
	PermissionManageBilling Permission = "manage_billing"
	PermissionSuperAdmin    Permission = "super_admin"
)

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

func (a *Admin) EffectivePermissions() []Permission {
	if a.IsSuperAdmin() {
		return AllPermissions()
	}
	if a.Permissions == nil {
		return []Permission{}
	}
	return a.Permissions
}
