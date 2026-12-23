package db

import (
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/google/uuid"
)

// emptySchema gives a test its own empty schema: a database to upgrade.
func emptySchema(t *testing.T) *sql.DB {
	t.Helper()
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	database, err := Connect()
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1) // the search path belongs to the connection
	database.SetConnMaxLifetime(0)
	database.SetConnMaxIdleTime(0)
	schema := "test_" + uuid.NewString()[:8]
	if _, err := database.Exec(`CREATE SCHEMA ` + schema + `; SET search_path TO ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		database.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		database.Close()
	})
	return database
}

func mustExec(t *testing.T, database *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := database.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func createAll(t *testing.T, database *sql.DB) *UserStore {
	t.Helper()
	users := NewUserStore(database)
	for _, s := range []interface{ CreateTables() error }{users, NewRepositoryStore(database), NewIntegrationStore(database)} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	return users
}

// Upgrading: everyone keeps what they had when roles were global.
func TestPermissionsMigration(t *testing.T) {
	database := emptySchema(t)
	mustExec(t, database, `CREATE TABLE users (id UUID PRIMARY KEY, github_id INTEGER UNIQUE, github_login VARCHAR(255) UNIQUE, email VARCHAR(255) UNIQUE,
		name VARCHAR(255), avatar_url VARCHAR(512), password_hash VARCHAR(255), is_local_user BOOLEAN DEFAULT FALSE, github_access_token TEXT,
		local_role VARCHAR(20), github_teams TEXT, created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL)`)
	mustExec(t, database, `CREATE TABLE role_mappings (id UUID PRIMARY KEY, github_org VARCHAR(255) NOT NULL, team_slug VARCHAR(255) NOT NULL,
		role VARCHAR(20) NOT NULL, created_at TIMESTAMP NOT NULL)`)
	mustExec(t, database, `INSERT INTO role_mappings VALUES ($1, 'acme', 'infra', 'approver', now())`, uuid.NewString())
	ids := map[string]string{}
	for name, u := range map[string][2]any{"admin": {"admin", nil}, "plain": {nil, `["acme/other"]`}, "team": {nil, `["acme/infra"]`}, "both": {"member", `["acme/infra"]`}} {
		ids[name] = uuid.NewString()
		mustExec(t, database, `INSERT INTO users (id, email, name, local_role, github_teams, created_at, updated_at) VALUES ($1, $2, '', $3, $4, now(), now())`,
			ids[name], name+"@test.invalid", u[0], u[1])
	}
	users := createAll(t, database)
	createAll(t, database) // starting again changes nothing
	for name, want := range map[string]auth.Role{"admin": auth.RoleAdmin, "plain": auth.RoleMember, "team": auth.RoleApprover, "both": auth.RoleApprover} {
		a, err := users.GetAccess(ids[name])
		if err != nil || a.Highest() != want || !a.CanProject(want, "any") {
			t.Errorf("%s = %+v %v, want %s everywhere", name, a, err, want)
		}
	}
	list, err := users.ListPermissions()
	if err != nil || len(list) != 4 {
		t.Fatalf("permissions = %+v %v", list, err)
	}
	// Out of the team, out of its role.
	if err := users.SetGitHubTeams(ids["team"], nil); err != nil {
		t.Fatal(err)
	}
	if a, _ := users.GetAccess(ids["team"]); a.Highest() != auth.RoleNone {
		t.Errorf("left the team and is still %s", a.Highest())
	}
}

// GitHub hides the email of many people, and someone may already have an
// account with a password: both can sign in with GitHub.
func TestGitHubUsersEmail(t *testing.T) {
	users := createAll(t, emptySchema(t))
	if _, err := users.CreateInitialAdmin("root@test.invalid", "hash", "Root"); err != nil {
		t.Fatal(err)
	}
	for id, email := range map[int64]string{1: "", 2: "", 3: "Root@test.invalid", 4: "own@test.invalid"} {
		u, err := users.GetOrCreateUser(&auth.User{GitHubID: sql.NullInt64{Int64: id, Valid: true}, GitHubLogin: sql.NullString{String: "gh" + string(rune('0'+id)), Valid: true}, Email: email})
		if err != nil {
			t.Fatalf("user %d: %v", id, err)
		}
		if want := map[int64]string{4: "own@test.invalid"}[id]; u.Email != want {
			t.Errorf("user %d email = %q, want %q", id, u.Email, want)
		}
		if again, err := users.GetUserByID(u.ID); err != nil || again.ID != u.ID {
			t.Errorf("user %d read again: %v", id, err)
		}
	}
}

func TestPermissions(t *testing.T) {
	database := emptySchema(t)
	users := createAll(t, database)
	first, err := users.CreateInitialAdmin("root@test.invalid", "hash", "Root")
	if err != nil {
		t.Fatal(err)
	}
	invite := func(email string, g ...auth.Grant) string {
		t.Helper()
		tx, err := database.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		u, err := users.CreateInvitedLocalUser(tx, email, "hash", "", g, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	ecr := auth.Scope{Project: "p", Group: "qa", Application: "ecr"}
	ana := invite("ana@test.invalid", auth.Grant{Role: auth.RoleApprover, Scope: ecr})
	can := func(id string, min auth.Role, app string) bool {
		a, err := users.GetAccess(id)
		return err == nil && a.Can(min, "p", app)
	}
	if !can(ana, auth.RoleApprover, "ecr@qa") || can(ana, auth.RoleReadOnly, "vpc@qa") {
		t.Fatal("the invitation's permission is not what she has")
	}

	// One invitation, several places.
	vpc := auth.Scope{Project: "p", Group: "prod", Application: "vpc"}
	bob := invite("bob@test.invalid", auth.Grant{Role: auth.RoleMember, Scope: ecr}, auth.Grant{Role: auth.RoleMember, Scope: vpc})
	if !can(bob, auth.RoleMember, "ecr@qa") || !can(bob, auth.RoleMember, "vpc@prod") || can(bob, auth.RoleReadOnly, "vpc@qa") {
		t.Fatal("the invitation's places are not what they have")
	}
	if err := users.RemoveUser(bob); err != nil {
		t.Fatal(err)
	}

	// The same who and where is one permission: the role changes.
	if err := users.SetPermissions(ana, []auth.Grant{{Role: auth.RoleReadOnly, Scope: ecr}}, first.ID); err != nil || can(ana, auth.RoleMember, "ecr@qa") || !can(ana, auth.RoleReadOnly, "ecr@qa") {
		t.Fatalf("role change: %v", err)
	}
	list, _ := users.ListPermissions()
	i := slices.IndexFunc(list, func(p Permission) bool { return p.UserID == ana })
	if len(list) != 2 || i < 0 {
		t.Fatalf("permissions = %+v", list)
	}
	p := list[i]
	if err := users.DeletePermission(p.ID); err != nil || can(ana, auth.RoleReadOnly, "ecr@qa") {
		t.Fatalf("deleted: %v", err)
	}
	if err := users.DeletePermission(p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted twice: %v", err)
	}
	if err := users.SetPermissions(ana, []auth.Grant{{Role: auth.RoleAdmin, Scope: auth.Scope{Project: "p"}}}, ""); err == nil {
		t.Fatal("the database accepted an admin of one project")
	}

	// There is always an admin, and one that doesn't depend on a team.
	list, _ = users.ListPermissions()
	if err := users.DeletePermission(list[0].ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("last admin's permission: %v", err)
	}
	if err := users.SetPermissions(first.ID, []auth.Grant{{Role: auth.RoleMember}}, ""); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("last admin demoted: %v", err)
	}
	if err := users.RemoveUser(first.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("last admin removed: %v", err)
	}
	if err := users.SetProjectTeams("", []auth.Grant{{Role: auth.RoleAdmin, Team: "acme/infra"}}); err != nil {
		t.Fatal(err)
	}
	users.SetGitHubTeams(ana, []string{"acme/infra"})
	if a, _ := users.GetAccess(ana); !a.IsAdmin() {
		t.Fatal("not admin through the team")
	}
	if err := users.RemoveUser(first.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("only a team's admins would be left: %v", err)
	}
	if err := users.SetPermissions(ana, []auth.Grant{{Role: auth.RoleAdmin}}, ""); err != nil {
		t.Fatal(err)
	}

	// What a project's manifest gives to teams replaces what it gave before.
	users.SetGitHubTeams(ana, []string{"acme/dev"})
	dev := func(role auth.Role, group string) auth.Grant {
		return auth.Grant{Team: "acme/dev", Role: role, Scope: auth.Scope{Group: group}}
	}
	teams := func() string {
		out := ""
		list, _ := users.ListPermissions()
		for _, p := range list {
			if p.Team == "acme/dev" {
				out += p.Project + "/" + p.Group + "=" + string(p.Role) + " "
			}
		}
		return out
	}
	if err := users.SetProjectTeams("p", []auth.Grant{dev(auth.RoleApprover, "qa"), dev(auth.RoleMember, "qa"), dev(auth.RoleReadOnly, "prod")}); err != nil || teams() != "p/prod=read-only p/qa=approver " {
		t.Fatalf("teams = %q %v", teams(), err)
	}
	users.SetProjectTeams("other", []auth.Grant{dev(auth.RoleMember, "")})
	if err := users.SetProjectTeams("p", []auth.Grant{dev(auth.RoleMember, "prod")}); err != nil || teams() != "other/=member p/prod=member " {
		t.Fatalf("teams = %q %v", teams(), err)
	}

	// A project's teams only count when their organization is connected.
	users.SetProjectTeams("p", []auth.Grant{dev(auth.RoleMember, "prod")})
	inProject := func() bool {
		a, err := users.GetAccess(ana)
		return err == nil && slices.ContainsFunc(a.Grants, func(g auth.Grant) bool { return g.Team == "acme/dev" && g.Project == "p" })
	}
	if inProject() {
		t.Fatal("a team of an organization that isn't connected got permissions")
	}
	orgs := NewIntegrationStore(database)
	for id, i := range map[int64]Installation{1: {AccountLogin: "ACME", AccountType: "User"}, 2: {AccountLogin: "other", AccountType: "Organization"}} {
		i.InstallationID, i.AddedBy = id, first.ID
		if err := orgs.UpsertInstallation(&i); err != nil {
			t.Fatal(err)
		}
	}
	if inProject() {
		t.Fatal("neither a personal account nor another organization connects acme")
	}
	if err := orgs.UpsertInstallation(&Installation{InstallationID: 3, AccountLogin: "Acme", AccountType: "Organization", AddedBy: first.ID}); err != nil || !inProject() {
		t.Fatalf("connected and still nothing: %v", err)
	}
	if err := orgs.DeleteInstallation(3); err != nil || inProject() {
		t.Fatalf("disconnected and still in: %v", err)
	}

	// Removed: no access, not listed, history kept; back with an invitation.
	users.SetGitHubToken(first.ID, "")
	invitations := NewIntegrationStore(database)
	for email, token := range map[string]string{"Root@test.invalid": "theirs", "other@test.invalid": "other"} {
		if _, err := invitations.CreateInvitation(email, []auth.Grant{{Role: auth.RoleAdmin}}, token, ana, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if err := users.RemoveUser(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := invitations.GetOpenInvitation("theirs"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("an old invitation lets them back in: %v", err)
	}
	if _, err := invitations.GetOpenInvitation("other"); err != nil {
		t.Fatalf("someone else's invitation: %v", err)
	}
	if _, err := users.GetAccess(first.ID); !errors.Is(err, ErrRemoved) {
		t.Fatalf("removed: %v", err)
	}
	if u, err := users.ListUsersWithAccess(); err != nil || len(u) != 1 || u[0].User.ID != ana {
		t.Fatalf("users = %+v %v", u, err)
	}
	if _, err := users.GetUserByID(first.ID); err != nil {
		t.Fatalf("the history lost who it was: %v", err)
	}
	if revoked, err := users.SessionsRevokedAt(first.ID); err != nil || time.Since(revoked) > time.Minute {
		t.Fatalf("session still open: %v %v", revoked, err)
	}
	if back := invite("root@test.invalid", auth.Grant{Role: auth.RoleMember, Scope: auth.Scope{Project: "p"}}); back != first.ID {
		t.Fatal("invited again as someone else")
	}
	if a, err := users.GetAccess(first.ID); err != nil || a.IsAdmin() || !a.CanProject(auth.RoleMember, "p") {
		t.Fatalf("back with %+v %v: only what the invitation gives", a, err)
	}
}
