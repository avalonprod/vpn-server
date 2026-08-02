package model

import "testing"

func TestOwnerHasEverything(t *testing.T) {
	owner := &Admin{Role: RoleOwner}

	for _, p := range AllPermissions() {
		if !owner.Can(p) {
			t.Fatalf("owner must have %s", p)
		}
	}
	if !owner.IsSuperAdmin() || !owner.CanDeleteOrganization() {
		t.Fatal("owner must have full access")
	}
}

func TestAdminPermissions(t *testing.T) {
	admin := &Admin{Role: RoleAdmin, Permissions: []Permission{PermissionManageUsers}}

	if !admin.Can(PermissionManageUsers) {
		t.Fatal("admin must have its own permission")
	}
	for _, p := range []Permission{
		PermissionManageServers,
		PermissionInviteAdmins,
		PermissionDeleteAdmins,
		PermissionManageBilling,
	} {
		if admin.Can(p) {
			t.Fatalf("admin must not have %s", p)
		}
	}
	if admin.IsSuperAdmin() || admin.CanDeleteOrganization() {
		t.Fatal("plain admin is neither super admin nor organization owner")
	}
}

func TestSuperAdminPermission(t *testing.T) {
	super := &Admin{Role: RoleAdmin, Permissions: []Permission{PermissionSuperAdmin}}

	for _, p := range AllPermissions() {
		if !super.Can(p) {
			t.Fatalf("super admin must have %s", p)
		}
	}
	if !super.IsSuperAdmin() {
		t.Fatal("super_admin permission must grant super admin status")
	}
	if super.CanDeleteOrganization() {
		t.Fatal("super admin must not be able to delete the organization")
	}
}

func TestEffectivePermissions(t *testing.T) {
	owner := &Admin{Role: RoleOwner}
	if len(owner.EffectivePermissions()) != len(AllPermissions()) {
		t.Fatal("owner must expose all permissions")
	}

	admin := &Admin{Role: RoleAdmin}
	if got := admin.EffectivePermissions(); got == nil || len(got) != 0 {
		t.Fatalf("admin without permissions must expose an empty list, got %v", got)
	}
}

func TestNormalizePermissions(t *testing.T) {
	got := NormalizePermissions([]Permission{
		PermissionInviteAdmins,
		PermissionInviteAdmins,
		"unknown",
	})
	if len(got) != 1 || got[0] != PermissionInviteAdmins {
		t.Fatalf("unexpected result: %v", got)
	}
}
