package auth

import (
	"os"
	"slices"
	"strings"
)

// Role is what a user may do in TowerCrane, somewhere (see Access):
//
//	read-only  view: Applications, plans, logs, history and rollouts
//	member     read-only + refresh and run plans
//	approver   member + confirm ("yes") or discard plans, apply, run Jobs
//	admin      everything: destroy, emergencies, rollouts, settings and
//	           people. Always global.
type Role string

const (
	RoleNone     Role = ""
	RoleReadOnly Role = "read-only"
	RoleMember   Role = "member"
	RoleApprover Role = "approver"
	RoleAdmin    Role = "admin"
)

var roleRank = map[Role]int{RoleNone: 0, RoleReadOnly: 1, RoleMember: 2, RoleApprover: 3, RoleAdmin: 4}

// RoleNames lists the roles for error messages.
const RoleNames = "read-only, member, approver or admin"

// ParseRole validates a role name coming from user input.
func ParseRole(s string) (Role, bool) {
	r := Role(s)
	if r == RoleNone {
		return r, false
	}
	_, ok := roleRank[r]
	return r, ok
}

// AtLeast reports whether r grants at least the permissions of min.
func (r Role) AtLeast(min Role) bool { return roleRank[r] > 0 && roleRank[r] >= roleRank[min] }

// MaxRole returns the most privileged of the given roles.
func MaxRole(roles ...Role) Role {
	best := RoleNone
	for _, r := range roles {
		if roleRank[r] > roleRank[best] {
			best = r
		}
	}
	return best
}

// IsBootstrapAdmin reports whether the user, or one of their GitHub teams
// ("org/slug"), is listed in TOWERCRANE_ADMINS, a comma-separated list of
// GitHub logins, emails and teams ("@org/slug"). This is how the very
// first admin is created, and a way back in if every admin gets locked out.
func IsBootstrapAdmin(githubLogin, email string, teams []string) bool {
	for _, entry := range strings.Split(os.Getenv("TOWERCRANE_ADMINS"), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if (githubLogin != "" && strings.EqualFold(entry, githubLogin)) ||
			(email != "" && strings.EqualFold(entry, email)) {
			return true
		}
	}
	return slices.ContainsFunc(AdminTeams(), func(t string) bool { return slices.Contains(teams, t) })
}

// AdminTeams lists the GitHub teams in TOWERCRANE_ADMINS.
func AdminTeams() []string {
	out := []string{}
	for _, entry := range strings.Split(os.Getenv("TOWERCRANE_ADMINS"), ",") {
		entry = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(entry), "@"))
		if strings.Contains(entry, "/") { // neither a login nor an email has one
			out = append(out, entry)
		}
	}
	return out
}
