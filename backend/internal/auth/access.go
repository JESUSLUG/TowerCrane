package auth

import "strings"

// Scope is where a permission applies, from the widest to the narrowest:
//
//	{}                            everything
//	{Project}                     a project
//	{Project, Group}              every Application of a group
//	{Project, Group, Application} one Application in a group
//	{Project, Application}        one Application that isn't in a group
type Scope struct {
	Project     string `json:"project_id,omitempty"`
	Group       string `json:"group,omitempty"`
	Application string `json:"application,omitempty"` // metadata.name, without the group
}

// Valid reports a scope with nothing missing in between.
func (s Scope) Valid() bool {
	return s.Project != "" || (s.Group == "" && s.Application == "")
}

// covers reports whether an Application instance ("app" or "app@group") is
// inside the scope.
func (s Scope) covers(project, instance string) bool {
	app, group, _ := strings.Cut(instance, "@")
	switch {
	case s.Project == "":
		return s.Valid()
	case s.Project != project:
		return false
	case s.Application != "":
		return s.Application == app && s.Group == group
	case s.Group != "":
		return s.Group == group
	}
	return true
}

func (s Scope) wholeProject(project string) bool {
	return s.Valid() && s.Group == "" && s.Application == "" && (s.Project == "" || s.Project == project)
}

// Grant is one permission of a user: a role somewhere. Permissions add up,
// they never subtract.
type Grant struct {
	Role Role `json:"role"`
	Scope
	// Team is the GitHub team ("org/slug") it comes from; "" when it was
	// given to the person.
	Team string `json:"team,omitempty"`
}

// Access is everything a user may do.
type Access struct {
	Grants []Grant `json:"permissions"`
	// Bootstrap: the user, or one of their teams, is listed in
	// TOWERCRANE_ADMINS.
	Bootstrap bool `json:"bootstrap"`
}

// IsAdmin: admin is always global, a scoped one is not an admin.
func (a Access) IsAdmin() bool {
	if a.Bootstrap {
		return true
	}
	for _, g := range a.Grants {
		if g.Role == RoleAdmin && g.Scope == (Scope{}) {
			return true
		}
	}
	return false
}

func (a Access) any(min Role, in func(Scope) bool) bool {
	if a.IsAdmin() {
		return true
	}
	if min == RoleAdmin {
		return false
	}
	for _, g := range a.Grants {
		if g.Role != RoleAdmin && g.Role.AtLeast(min) && in(g.Scope) {
			return true
		}
	}
	return false
}

// Can reports whether the user has at least min on an Application instance.
func (a Access) Can(min Role, project, instance string) bool {
	return a.any(min, func(s Scope) bool { return s.covers(project, instance) })
}

// CanProject reports whether the user has at least min on a whole project.
func (a Access) CanProject(min Role, project string) bool {
	return a.any(min, func(s Scope) bool { return s.wholeProject(project) })
}

// CanSomewhere reports whether the user has at least min on any part of a
// project.
func (a Access) CanSomewhere(min Role, project string) bool {
	return a.any(min, func(s Scope) bool { return (s.Project != "" && s.Project == project) || s.wholeProject(project) })
}

// CanGroup reports whether the user has at least min on every Application of
// a group.
func (a Access) CanGroup(min Role, project, group string) bool {
	return a.any(min, func(s Scope) bool {
		return s.wholeProject(project) || (s.Project == project && s.Group == group && s.Application == "")
	})
}

// CanInGroup reports at least `min` on a group or on any of its Applications.
func (a Access) CanInGroup(min Role, project, group string) bool {
	return a.any(min, func(s Scope) bool {
		return s.wholeProject(project) || (s.Project == project && s.Group == group)
	})
}

// Highest is the user's highest role anywhere ("" without permissions).
func (a Access) Highest() Role {
	if a.IsAdmin() {
		return RoleAdmin
	}
	best := RoleNone
	for _, g := range a.Grants {
		if g.Role != RoleAdmin {
			best = MaxRole(best, g.Role)
		}
	}
	return best
}
