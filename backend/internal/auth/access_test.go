package auth

import "testing"

func TestAccess(t *testing.T) {
	at := func(r Role, p, g, a string) Grant { return Grant{Role: r, Scope: Scope{p, g, a}} }
	infra := Access{Grants: []Grant{at(RoleApprover, "platform", "qa", ""), at(RoleReadOnly, "platform", "", "")}}
	one := Access{Grants: []Grant{at(RoleApprover, "platform", "qa", "ecr")}}
	loose := Access{Grants: []Grant{at(RoleMember, "platform", "", "ecr")}}
	global := Access{Grants: []Grant{at(RoleMember, "", "", "")}}
	admin := Access{Grants: []Grant{at(RoleAdmin, "", "", "")}}
	scopedAdmin := Access{Grants: []Grant{at(RoleAdmin, "platform", "", "")}}
	broken := Access{Grants: []Grant{at(RoleApprover, "", "qa", "")}}

	for _, c := range []struct {
		what string
		got  bool
		want bool
	}{
		{"approver of the group", infra.Can(RoleApprover, "platform", "ecr@qa"), true},
		{"only read-only in the others", infra.Can(RoleMember, "platform", "ecr@prod"), false},
		{"permissions add up", infra.Can(RoleReadOnly, "platform", "ecr@prod"), true},
		{"another project", infra.Can(RoleReadOnly, "apps", "ecr@qa"), false},
		{"a group's approver isn't the project's", infra.CanProject(RoleApprover, "platform"), false},
		{"but is one somewhere in it", infra.CanSomewhere(RoleApprover, "platform"), true},
		{"one Application", one.Can(RoleApprover, "platform", "ecr@qa"), true},
		{"not its neighbour", one.Can(RoleReadOnly, "platform", "vpc@qa"), false},
		{"not in another group", one.Can(RoleReadOnly, "platform", "ecr@prod"), false},
		{"not the group", one.CanGroup(RoleReadOnly, "platform", "qa"), false},
		{"not one with a longer name", one.Can(RoleReadOnly, "platform", "ecr2@qa"), false},
		{"not one without group", one.Can(RoleReadOnly, "platform", "ecr"), false},
		{"without groups", loose.Can(RoleMember, "platform", "ecr"), true},
		{"without groups isn't in any", loose.Can(RoleReadOnly, "platform", "ecr@qa"), false},
		{"everywhere", global.Can(RoleMember, "any", "x@y"), true},
		{"everywhere, whole project", global.CanProject(RoleMember, "any"), true},
		{"a member can't approve", global.Can(RoleApprover, "any", "x@y"), false},
		{"admin", admin.IsAdmin() && admin.Can(RoleAdmin, "any", "x"), true},
		{"a scoped admin is nothing", scopedAdmin.IsAdmin() || scopedAdmin.Can(RoleReadOnly, "platform", "x"), false},
		{"an incomplete scope is nothing", broken.CanSomewhere(RoleReadOnly, "") || broken.Can(RoleReadOnly, "", "x@qa"), false},
		{"nobody", Access{}.CanSomewhere(RoleReadOnly, "platform"), false},
		{"TOWERCRANE_ADMINS", Access{Bootstrap: true}.IsAdmin(), true},
	} {
		if c.got != c.want {
			t.Errorf("%s: got %v", c.what, c.got)
		}
	}
	if infra.Highest() != RoleApprover || (Access{}).Highest() != RoleNone || admin.Highest() != RoleAdmin {
		t.Error("Highest")
	}
}
