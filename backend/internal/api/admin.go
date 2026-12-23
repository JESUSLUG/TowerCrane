package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

// AdminHandler manages people and permissions (who + role + where). Every
// route is admin-only.
type AdminHandler struct {
	userStore *db.UserStore
	scopes    *scopeCatalog
}

func NewAdminHandler(userStore *db.UserStore, scopes *scopeCatalog) *AdminHandler {
	return &AdminHandler{userStore: userStore, scopes: scopes}
}

// scopeCatalog knows the projects, groups and Applications a permission can
// point to, from what TowerCrane last read of each project.
type scopeCatalog struct {
	projects  *db.ProjectStore
	snapshots *SnapshotStore
}

type projectScope struct {
	ID   string `json:"project_id"`
	Name string `json:"name"`
	// Known is false while TowerCrane hasn't read the project's manifests, or
	// they have errors: the lists may be incomplete.
	Known        bool               `json:"known"`
	Groups       []string           `json:"groups"`
	Applications []applicationScope `json:"applications"`
	file, url    string             // its Project manifest
}

type applicationScope struct {
	Application string `json:"application"`
	Group       string `json:"group,omitempty"`
}

func (s *scopeCatalog) list() ([]projectScope, error) {
	projects, err := s.projects.List()
	if err != nil {
		return nil, err
	}
	out := make([]projectScope, 0, len(projects))
	for _, p := range projects {
		ps := projectScope{ID: p.ID, Name: p.Name, Groups: []string{}, Applications: []applicationScope{}}
		if p.ManifestFile != "" {
			ps.file, ps.url = p.ManifestFile, p.Config.URL+"/blob/"+p.Config.DefaultBranch+"/"+p.ManifestFile
		}
		if snap := s.snapshots.Get(p.ID); snap != nil {
			loaded := manifest.LoadIn(snap.Files, s.projects.Layout(p.ID))
			ps.Known = len(loaded.Errors) == 0
			for _, g := range loaded.Groups {
				ps.Groups = append(ps.Groups, g.Metadata.Name)
			}
			for _, a := range loaded.Apps {
				ps.Applications = append(ps.Applications, applicationScope{Application: a.App, Group: a.Group})
			}
		}
		out = append(out, ps)
	}
	return out, nil
}

// missing says what a scope points to that no longer exists ("" when all of
// it does, or TowerCrane can't tell).
func missing(projects []projectScope, s auth.Scope) string {
	if s.Project == "" {
		return ""
	}
	i := slices.IndexFunc(projects, func(p projectScope) bool { return p.ID == s.Project })
	if i < 0 {
		return "this project no longer exists"
	}
	p := projects[i]
	switch {
	case !p.Known:
		return ""
	case s.Group != "" && !slices.Contains(p.Groups, s.Group):
		return "no group " + s.Group + " in " + p.Name
	case s.Application != "" && !slices.Contains(p.Applications, applicationScope{s.Application, s.Group}):
		return "no Application " + manifest.InstanceName(s.Application, s.Group) + " in " + p.Name
	}
	return ""
}

// places is where a role is given from the Team page. It reads like
// spec.access in project.yaml: no project is everything; a project alone, all
// of it; groups, those groups; applications, those Applications (only in
// those groups, if there are any).
type places struct {
	Project      string   `json:"project_id"`
	Groups       []string `json:"groups"`
	Applications []string `json:"applications"`
}

// bindStrict reads a request that gives permissions. A field it doesn't know
// is an error: ignoring a misspelled place would give the role everywhere.
func bindStrict(c *gin.Context, req any) error {
	d := json.NewDecoder(c.Request.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(req); err != nil {
		return err
	}
	return binding.Validator.ValidateStruct(req)
}

// grants turns a role and its places into one permission for each place.
func (s *scopeCatalog) grants(role auth.Role, at places) ([]auth.Grant, error) {
	if _, ok := auth.ParseRole(string(role)); !ok {
		return nil, errors.New("role must be " + auth.RoleNames)
	}
	if at.Project == "" {
		if len(at.Groups)+len(at.Applications) > 0 {
			return nil, errors.New("a group or an Application needs its project_id")
		}
		return []auth.Grant{{Role: role}}, nil
	}
	if role == auth.RoleAdmin {
		return nil, errors.New("admin is always global")
	}
	projects, err := s.list()
	if err != nil {
		return nil, errors.New("failed to list the projects")
	}
	i := slices.IndexFunc(projects, func(p projectScope) bool { return p.ID == at.Project })
	if i < 0 {
		return nil, errors.New("this project no longer exists")
	}
	return projects[i].grants(role, at)
}

func (p projectScope) grants(role auth.Role, at places) ([]auth.Grant, error) {
	var out []auth.Grant
	add := func(group, application string) {
		g := auth.Grant{Role: role, Scope: auth.Scope{Project: p.ID, Group: group, Application: application}}
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	for _, g := range at.Groups {
		if !slices.Contains(p.Groups, g) {
			return nil, fmt.Errorf("no group %q in %s", g, p.Name)
		}
		if len(at.Applications) == 0 {
			add(g, "")
		}
	}
	for _, name := range at.Applications {
		found := false
		for _, a := range p.Applications {
			if a.Application == name && (len(at.Groups) == 0 || slices.Contains(at.Groups, a.Group)) {
				found = true
				add(a.Group, name)
			}
		}
		switch {
		case !found && len(at.Groups) > 0:
			return nil, fmt.Errorf("no Application %q in %s of %s", name, strings.Join(at.Groups, ", "), p.Name)
		case !found:
			return nil, fmt.Errorf("no Application %q in %s", name, p.Name)
		}
	}
	if len(out) == 0 {
		add("", "")
	}
	return out, nil
}

// notConnected says why a team named by a project gets nothing.
func notConnected(team string) string {
	org, _, _ := strings.Cut(team, "/")
	return "organization " + org + " is not connected"
}

// ListScopes is what a permission can point to.
func (h *AdminHandler) ListScopes(c *gin.Context) {
	list, err := h.scopes.list()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list the projects"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"projects": list})
}

type adminUserDTO struct {
	UserResponseDTO
	Role  auth.Role `json:"role"` // the highest one, anywhere
	Local bool      `json:"local"`
	auth.Access
}

func (h *AdminHandler) ListUsers(c *gin.Context) {
	users, err := h.userStore.ListUsersWithAccess()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list users"})
		return
	}
	out := make([]adminUserDTO, 0, len(users))
	for _, u := range users {
		out = append(out, adminUserDTO{UserResponseDTO: userToDTO(u.User), Role: u.Access.Highest(), Local: u.Local, Access: u.Access})
	}
	c.JSON(http.StatusOK, gin.H{"users": out})
}

// RemoveUser takes a person out of TowerCrane: their session ends and they
// can't sign in until they are invited again.
func (h *AdminHandler) RemoveUser(c *gin.Context) {
	id := c.Param("user_id")
	if id == c.GetString("user_id") {
		c.JSON(http.StatusConflict, gin.H{"error": "you can't remove yourself; ask another admin"})
		return
	}
	access, err := h.userStore.GetAccess(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	if access.Bootstrap {
		c.JSON(http.StatusConflict, gin.H{"error": "this person, or one of their GitHub teams, is listed in TOWERCRANE_ADMINS: remove them there first"})
		return
	}
	if err := h.userStore.RemoveUser(id); err != nil {
		respondAccessError(c, err, "user not found")
		return
	}
	c.Status(http.StatusNoContent)
}

func respondAccessError(c *gin.Context, err error, notFound string) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": notFound})
	case errors.Is(err, db.ErrLastAdmin):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error() + "; give the role to someone else first"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save the change"})
	}
}

type permissionDTO struct {
	db.Permission
	// Missing says why the permission gives nothing: what it points to no
	// longer exists, or the team's organization isn't connected.
	Missing string `json:"missing,omitempty"`
	// File is the Project manifest that gives it to a team, and URL where to
	// see it.
	File string `json:"file,omitempty"`
	URL  string `json:"url,omitempty"`
}

func (h *AdminHandler) ListPermissions(c *gin.Context) {
	list, err := h.userStore.ListPermissions()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list permissions"})
		return
	}
	projects, err := h.scopes.list()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list the projects"})
		return
	}
	out := make([]permissionDTO, 0, len(list))
	for _, p := range list {
		dto := permissionDTO{Permission: p, Missing: missing(projects, p.Scope)}
		if p.NotConnected {
			dto.Missing = notConnected(p.Team)
		}
		if i := slices.IndexFunc(projects, func(x projectScope) bool { return p.Team != "" && x.ID == p.Project }); i >= 0 {
			dto.File, dto.URL = projects[i].file, projects[i].url
		}
		out = append(out, dto)
	}
	c.JSON(http.StatusOK, gin.H{"permissions": out, "admin_teams": auth.AdminTeams()})
}

// permissionRequest: who (a person) + role + where.
type permissionRequest struct {
	UserID string    `json:"user_id" binding:"required"`
	Role   auth.Role `json:"role"`
	places
}

// SetPermission gives a person a role in one or more places, or changes the
// one given there. GitHub teams get theirs from the Project manifests.
func (h *AdminHandler) SetPermission(c *gin.Context) {
	var req permissionRequest
	if err := bindStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if _, err := h.userStore.GetAccess(req.UserID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}
	grants, err := h.scopes.grants(req.Role, req.places)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.userStore.SetPermissions(req.UserID, grants, c.GetString("user_id")); err != nil {
		respondAccessError(c, err, "user not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"permissions": grants})
}

// DeletePermission takes back a person's permission. What a project gives to
// a team is taken back in its manifest.
func (h *AdminHandler) DeletePermission(c *gin.Context) {
	list, err := h.userStore.ListPermissions()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list permissions"})
		return
	}
	if slices.ContainsFunc(list, func(p db.Permission) bool { return p.ID == c.Param("permission_id") && p.Team != "" && p.Project != "" }) {
		c.JSON(http.StatusConflict, gin.H{"error": "this comes from the project's project.yaml (spec.access): change it there"})
		return
	}
	if err := h.userStore.DeletePermission(c.Param("permission_id")); err != nil {
		respondAccessError(c, err, "permission not found")
		return
	}
	c.Status(http.StatusNoContent)
}
