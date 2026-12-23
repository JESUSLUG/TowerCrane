package auth

import "testing"

func TestAtLeast(t *testing.T) {
	if !RoleAdmin.AtLeast(RoleApprover) || !RoleApprover.AtLeast(RoleApprover) {
		t.Error("admin and approver must be allowed to approve")
	}
	if RoleMember.AtLeast(RoleApprover) || RoleApprover.AtLeast(RoleAdmin) {
		t.Error("lower roles must not pass higher requirements")
	}
	if RoleReadOnly.AtLeast(RoleMember) || RoleNone.AtLeast(RoleReadOnly) || RoleNone.AtLeast(RoleNone) {
		t.Error("read-only can't run plans, and no role can't do anything")
	}
	if Role("bogus").AtLeast(RoleReadOnly) {
		t.Error("unknown roles must not pass any requirement")
	}
}

func TestParseRole(t *testing.T) {
	for _, ok := range []string{"read-only", "member", "approver", "admin"} {
		if _, valid := ParseRole(ok); !valid {
			t.Errorf("ParseRole(%q) should be valid", ok)
		}
	}
	for _, bad := range []string{"", "Admin", "root"} {
		if _, valid := ParseRole(bad); valid {
			t.Errorf("ParseRole(%q) should be invalid", bad)
		}
	}
}

func TestIsBootstrapAdmin(t *testing.T) {
	t.Setenv("TOWERCRANE_ADMINS", " alice , ops@example.com, @Acme/Infra,")
	if !IsBootstrapAdmin("Alice", "", nil) || !IsBootstrapAdmin("", "OPS@example.com", nil) || !IsBootstrapAdmin("eve", "", []string{"acme/infra"}) {
		t.Error("listed login/email/team must be bootstrap admins (case-insensitive)")
	}
	if IsBootstrapAdmin("", "", nil) || IsBootstrapAdmin("bob", "bob@example.com", []string{"acme/apps", "alice"}) {
		t.Error("unlisted or empty identities must not be bootstrap admins")
	}
}
