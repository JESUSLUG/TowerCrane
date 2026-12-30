package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/google/uuid"
)

// Permission is who + role + where: a role given to a person by an admin, or
// to a GitHub team by a Project manifest (see SetProjectTeams), everywhere or
// in part of a project (see auth.Scope).
type Permission struct {
	ID     string `json:"id"`
	UserID string `json:"user_id,omitempty"`
	auth.Grant
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// NotConnected: a project names a team of an organization that isn't
	// connected to TowerCrane, so it gives nothing.
	NotConnected bool `json:"-"`
}

// ErrLastAdmin: the change would leave TowerCrane without an admin.
var ErrLastAdmin = errors.New("at least one person must stay admin")

// createPermissions creates the table. The first time, everyone keeps what
// they had when roles were global: the role of each person and team, and
// member for whoever only had it by signing in. The old columns stay,
// unused, so going back to an older version works.
func (s *UserStore) createPermissions() error {
	var exists bool
	if err := s.db.QueryRow(`SELECT to_regclass('permissions') IS NOT NULL`).Scan(&exists); err != nil || exists {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`CREATE TABLE permissions (
			id UUID PRIMARY KEY,
			user_id UUID REFERENCES users(id),
			team VARCHAR(511) NOT NULL DEFAULT '',
			role VARCHAR(20) NOT NULL,
			project_id VARCHAR(36) NOT NULL DEFAULT '',
			group_name VARCHAR(63) NOT NULL DEFAULT '',
			application VARCHAR(63) NOT NULL DEFAULT '',
			created_by VARCHAR(36) NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL,
			CHECK ((user_id IS NULL) <> (team = '')),
			CHECK (project_id <> '' OR (group_name = '' AND application = '')),
			CHECK (role <> 'admin' OR project_id = '')
		)`,
		`CREATE UNIQUE INDEX permissions_who_where ON permissions
			((COALESCE(user_id::text, '')), team, project_id, group_name, application)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}

	now := time.Now()
	add := func(user any, team string, role auth.Role) error {
		_, err := tx.Exec(`INSERT INTO permissions (id, user_id, team, role, created_at) VALUES ($1, $2, $3, $4, $5)`,
			uuid.NewString(), user, team, string(role), now)
		return err
	}
	mapped := map[string]bool{}
	var old bool
	if err := tx.QueryRow(`SELECT to_regclass('role_mappings') IS NOT NULL`).Scan(&old); err != nil {
		return err
	}
	if old {
		rows, err := tx.Query(`SELECT github_org || '/' || team_slug, role FROM role_mappings`)
		if err != nil {
			return err
		}
		teams := map[string]auth.Role{}
		for rows.Next() {
			var team, role string
			if err := rows.Scan(&team, &role); err != nil {
				rows.Close()
				return err
			}
			teams[team] = auth.Role(role)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for team, role := range teams {
			if err := add(nil, team, role); err != nil {
				return err
			}
			mapped[team] = true
		}
	}
	rows, err := tx.Query(`SELECT id, COALESCE(local_role, ''), COALESCE(github_teams, '') FROM users`)
	if err != nil {
		return err
	}
	people := map[string]auth.Role{}
	for rows.Next() {
		var id, role, teams string
		if err := rows.Scan(&id, &role, &teams); err != nil {
			rows.Close()
			return err
		}
		if role == "" {
			for _, t := range parseTeams(teams) {
				if mapped[t] {
					role = "team"
				}
			}
		}
		if role == "" {
			role = string(auth.RoleMember)
		}
		if role != "team" {
			people[id] = auth.Role(role)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, role := range people {
		if err := add(id, "", role); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func parseTeams(data string) []string {
	var teams []string
	_ = json.Unmarshal([]byte(data), &teams)
	return teams
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

// connectedOrgs lists (in lower case) the organizations whose teams count in
// a project: where the GitHub App is installed, which only an admin can
// connect, and the legacy GITHUB_ORG. Without this, whoever writes a Project
// manifest could give permissions to a team of any organization.
func connectedOrgs(q querier) (map[string]bool, error) {
	rows, err := q.Query(`SELECT lower(account_login) FROM github_installations WHERE account_type = 'Organization'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	orgs := map[string]bool{}
	if legacy := strings.ToLower(strings.TrimSpace(os.Getenv("GITHUB_ORG"))); legacy != "" {
		orgs[legacy] = true
	}
	for rows.Next() {
		var org string
		if err := rows.Scan(&org); err != nil {
			return nil, err
		}
		orgs[org] = true
	}
	return orgs, rows.Err()
}

// ConnectedOrgs: see connectedOrgs.
func (s *IntegrationStore) ConnectedOrgs() (map[string]bool, error) { return connectedOrgs(s.db) }

func listPermissions(q querier) ([]Permission, error) {
	orgs, err := connectedOrgs(q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(`SELECT id, COALESCE(user_id::text, ''), team, role, project_id, group_name, application, created_by, created_at
		FROM permissions ORDER BY team, CASE WHEN team <> '' THEN project_id || ' ' || group_name || ' ' || application END, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Permission{}
	for rows.Next() {
		var p Permission
		if err := rows.Scan(&p.ID, &p.UserID, &p.Team, &p.Role, &p.Project, &p.Group, &p.Application, &p.CreatedBy, &p.CreatedAt); err != nil {
			return nil, err
		}
		org, _, _ := strings.Cut(p.Team, "/")
		p.NotConnected = p.Team != "" && p.Project != "" && !orgs[org]
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *UserStore) ListPermissions() ([]Permission, error) { return listPermissions(s.db) }

// accessOf adds up a person's permissions and their teams' (only teams of
// connected organizations).
func accessOf(userID string, teams []string, login, email string, all []Permission) auth.Access {
	in := map[string]bool{}
	for _, t := range teams {
		in[t] = true
	}
	a := auth.Access{Grants: []auth.Grant{}, Bootstrap: auth.IsBootstrapAdmin(login, email, teams)}
	for _, p := range all {
		if p.UserID == userID || (p.Team != "" && in[p.Team] && !p.NotConnected) {
			a.Grants = append(a.Grants, p.Grant)
		}
	}
	return a
}

// ErrRemoved: an admin removed the person.
var ErrRemoved = errors.New("this account was removed")

// GetAccess returns what a user may do. It is computed on every request, so
// changing a permission takes effect immediately.
func (s *UserStore) GetAccess(userID string) (auth.Access, error) {
	var teams, login, email string
	var removed bool
	if err := s.db.QueryRow(`SELECT COALESCE(github_teams, ''), COALESCE(github_login, ''), COALESCE(email, ''), removed_at IS NOT NULL
		FROM users WHERE id = $1`, userID).Scan(&teams, &login, &email, &removed); err != nil {
		return auth.Access{}, err
	}
	if removed {
		return auth.Access{}, ErrRemoved
	}
	all, err := s.ListPermissions()
	if err != nil {
		return auth.Access{}, err
	}
	return accessOf(userID, parseTeams(teams), login, email, all), nil
}

// UserWithAccess is a person and everything they may do.
type UserWithAccess struct {
	User   *auth.User
	Local  bool // signs in with email and password
	Access auth.Access
}

func (s *UserStore) ListUsersWithAccess() ([]UserWithAccess, error) { return listUsers(s.db) }

func listUsers(q querier) ([]UserWithAccess, error) {
	all, err := listPermissions(q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(`SELECT id, github_id, github_login, COALESCE(email, ''), COALESCE(name, ''), avatar_url,
		created_at, updated_at, COALESCE(github_teams, ''), COALESCE(is_local_user, FALSE)
		FROM users WHERE removed_at IS NULL ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserWithAccess
	for rows.Next() {
		u := UserWithAccess{User: &auth.User{}}
		var teams string
		if err := rows.Scan(&u.User.ID, &u.User.GitHubID, &u.User.GitHubLogin, &u.User.Email, &u.User.Name, &u.User.AvatarURL,
			&u.User.CreatedAt, &u.User.UpdatedAt, &teams, &u.Local); err != nil {
			return nil, err
		}
		u.Access = accessOf(u.User.ID, parseTeams(teams), u.User.GitHubLogin.String, u.User.Email, all)
		out = append(out, u)
	}
	return out, rows.Err()
}

// admins counts who can administer TowerCrane, and how many of them don't
// depend on a GitHub team (which GitHub may empty at any time).
func admins(q querier) (total, direct int, err error) {
	users, err := listUsers(q)
	if err != nil {
		return 0, 0, err
	}
	for _, u := range users {
		if !u.Access.IsAdmin() {
			continue
		}
		total++
		own := auth.Access{Bootstrap: auth.IsBootstrapAdmin(u.User.GitHubLogin.String, u.User.Email, nil)}
		for _, g := range u.Access.Grants {
			if g.Team == "" {
				own.Grants = append(own.Grants, g)
			}
		}
		if own.IsAdmin() {
			direct++
		}
	}
	return total, direct, nil
}

// changeAccess runs a change and undoes it if no admin would be left. One at
// a time, so two admins can't demote each other at once.
func (s *UserStore) changeAccess(change func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`LOCK TABLE permissions IN EXCLUSIVE MODE`); err != nil {
		return err
	}
	_, before, err := admins(tx)
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
	total, direct, err := admins(tx)
	if err != nil {
		return err
	}
	if total == 0 || (before > 0 && direct == 0) {
		return ErrLastAdmin
	}
	return tx.Commit()
}

// SetPermissions gives a person roles somewhere, replacing the ones they had
// right there. All of them or none.
func (s *UserStore) SetPermissions(userID string, grants []auth.Grant, by string) error {
	return s.changeAccess(func(tx *sql.Tx) error {
		for _, g := range grants {
			if _, err := tx.Exec(`INSERT INTO permissions (id, user_id, role, project_id, group_name, application, created_by, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT ((COALESCE(user_id::text, '')), team, project_id, group_name, application)
				DO UPDATE SET role = EXCLUDED.role, created_by = EXCLUDED.created_by, created_at = EXCLUDED.created_at`,
				uuid.NewString(), userID, string(g.Role), g.Project, g.Group, g.Application, by, time.Now()); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetProjectTeams replaces what a project gives to GitHub teams with what its
// manifest says. With the same team twice in one place, the highest role
// stays: permissions add up.
func (s *UserStore) SetProjectTeams(projectID string, grants []auth.Grant) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`LOCK TABLE permissions IN EXCLUSIVE MODE`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM permissions WHERE team <> '' AND project_id = $1`, projectID); err != nil {
		return err
	}
	highest := map[auth.Grant]auth.Role{} // by who and where
	for _, g := range grants {
		g.Project = projectID
		key := auth.Grant{Team: g.Team, Scope: g.Scope}
		highest[key] = auth.MaxRole(highest[key], g.Role)
	}
	for g, role := range highest {
		if _, err := tx.Exec(`INSERT INTO permissions (id, team, role, project_id, group_name, application, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			uuid.NewString(), g.Team, string(role), projectID, g.Group, g.Application, time.Now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *UserStore) DeletePermission(id string) error {
	return s.changeAccess(func(tx *sql.Tx) error {
		return oneRow(tx.Exec(`DELETE FROM permissions WHERE id = $1`, id))
	})
}

func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RemoveUser takes a person out: no permissions, no session and no way to
// sign in until they are invited again. Their GitHub token goes too, unless
// a repository connected without the GitHub App still reads with it, and so
// do their open invitations.
func (s *UserStore) RemoveUser(id string) error {
	return s.changeAccess(func(tx *sql.Tx) error {
		if err := oneRow(tx.Exec(`UPDATE users SET removed_at = $2, sessions_revoked_at = $3, github_teams = NULL, invited = FALSE,
			github_access_token = CASE WHEN EXISTS (SELECT 1 FROM repositories r WHERE r.connected_by = users.id AND r.installation_id IS NULL)
				THEN github_access_token END
			WHERE id = $1 AND removed_at IS NULL`, id, time.Now(), time.Now().UTC().Truncate(time.Second))); err != nil {
			return err
		}
		// An open invitation would let them back in.
		if _, err := tx.Exec(`DELETE FROM invitations WHERE accepted_at IS NULL
			AND lower(email) = (SELECT lower(email) FROM users WHERE id = $1)`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM permissions WHERE user_id = $1`, id)
		return err
	})
}

// IsRemoved reports whether an admin removed the person.
func (s *UserStore) IsRemoved(userID string) (bool, error) {
	var removed bool
	err := s.db.QueryRow(`SELECT removed_at IS NOT NULL FROM users WHERE id = $1`, userID).Scan(&removed)
	return removed, err
}

// grantUser gives a person a role inside tx, unless they already have a
// higher one right there.
func grantUser(tx *sql.Tx, userID string, g auth.Grant, by string) error {
	var current string
	err := tx.QueryRow(`SELECT role FROM permissions WHERE user_id = $1 AND project_id = $2 AND group_name = $3 AND application = $4 FOR UPDATE`,
		userID, g.Project, g.Group, g.Application).Scan(&current)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.Exec(`INSERT INTO permissions (id, user_id, role, project_id, group_name, application, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			uuid.NewString(), userID, string(g.Role), g.Project, g.Group, g.Application, by, time.Now())
		return err
	case err != nil:
		return err
	case auth.Role(current).AtLeast(g.Role):
		return nil
	}
	_, err = tx.Exec(`UPDATE permissions SET role = $5, created_by = $6 WHERE user_id = $1 AND project_id = $2 AND group_name = $3 AND application = $4`,
		userID, g.Project, g.Group, g.Application, string(g.Role), by)
	return err
}

// GitHubUser is someone who signed in with GitHub.
type GitHubUser struct{ ID, Login string }

// GitHubUsers lists who signed in with GitHub, to read their teams again.
func (s *UserStore) GitHubUsers() ([]GitHubUser, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(NULLIF(github_login, ''), email) FROM users WHERE github_id IS NOT NULL AND removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GitHubUser
	for rows.Next() {
		var u GitHubUser
		if err := rows.Scan(&u.ID, &u.Login); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
