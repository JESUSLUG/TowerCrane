package manifest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// AccessRule gives a GitHub team a role in the project (spec.access):
//
//	access:
//	  - team: acme/infra
//	    role: approver           # the whole project
//	  - team: acme/developers
//	    role: approver
//	    groups: [sandbox, qa]    # every Application of these groups
//	  - team: acme/data
//	    role: member
//	    applications: [ecr]      # this Application, in all its groups
//
// With groups and applications, those Applications in those groups. Rules
// add up. Admin is global, so a project can't give it.
type AccessRule struct {
	Team         string   `yaml:"team" json:"team"`
	Role         string   `yaml:"role" json:"role"`
	Groups       []string `yaml:"groups" json:"groups,omitempty"`
	Applications []string `yaml:"applications" json:"applications,omitempty"`
}

// TeamAccess is a rule in one place: the project (no Group or Application),
// a Group, or one Application (in Group, or without one).
type TeamAccess struct {
	Team, Role, Group, Application string
}

var teamRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9_][a-z0-9_-]*$`)

func (a *AccessRule) check() error {
	a.Team = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(a.Team), "@"))
	if !teamRe.MatchString(a.Team) {
		return fmt.Errorf(`team must look like "org/team-slug", got %q`, a.Team)
	}
	switch a.Role {
	case "read-only", "member", "approver":
	case "admin":
		return fmt.Errorf("role admin is global: a project can't give it (the server's TOWERCRANE_ADMINS does)")
	default:
		return fmt.Errorf("role must be read-only, member or approver, got %q", a.Role)
	}
	return nil
}

// resolveAccess turns the Project's rules into places. A rule on something
// that doesn't exist makes all of them invalid.
func (r *LoadResult) resolveAccess(p *ProjectManifest) ([]TeamAccess, error) {
	var out []TeamAccess
	for i, a := range p.Spec.Access {
		bad := func(format string, args ...any) error {
			return fmt.Errorf("%s: spec.access[%d] (%s): %s", p.File, i, a.Team, fmt.Sprintf(format, args...))
		}
		for _, g := range a.Groups {
			if r.Group(g) == nil {
				return nil, bad("no valid Group %q in the project", g)
			}
			if len(a.Applications) == 0 {
				out = append(out, TeamAccess{Team: a.Team, Role: a.Role, Group: g})
			}
		}
		for _, name := range a.Applications {
			found := false
			for _, app := range r.Apps {
				if app.App == name && (len(a.Groups) == 0 || slices.Contains(a.Groups, app.Group)) {
					found = true
					out = append(out, TeamAccess{Team: a.Team, Role: a.Role, Group: app.Group, Application: name})
				}
			}
			switch {
			case !found && len(a.Groups) > 0:
				return nil, bad("no valid Application %q in %s", name, strings.Join(a.Groups, ", "))
			case !found:
				return nil, bad("no valid Application %q in the project", name)
			}
		}
		if len(a.Groups) == 0 && len(a.Applications) == 0 {
			out = append(out, TeamAccess{Team: a.Team, Role: a.Role})
		}
	}
	return out, nil
}
