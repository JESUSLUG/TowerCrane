package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// What each route needs, for a project with ecr and vpc in the group qa, and
// ecr in prod. Every route must be here: a new one without its rule fails.
const (
	public    = "public"
	signedIn  = "signed in" // the handler lists only what the caller sees
	adminOnly = "admin"
	// <role> on ecr@qa is enough; without any permission there, it is a 404.
	onApp = " on ecr@qa"
	// <role> on any part of the project: the handler shows or runs only that
	// part (a Job is checked again on its Application).
	onPart = " on part of the project"
	// <role> on everything in the group qa.
	onGroup = " on the group qa"
	// <role> on the whole project.
	onProject = " on the project"
)

var routeRules = map[string]string{
	"GET /health":                                            public,
	"GET /auth/login":                                        public,
	"GET /auth/callback":                                     public,
	"POST /auth/login-local":                                 public,
	"GET /setup/status":                                      public,
	"POST /setup":                                            public,
	"GET /invitations/:token":                                public,
	"POST /invitations/:token/accept":                        public,
	"POST /webhooks/github":                                  public,
	"GET /user":                                              signedIn,
	"POST /auth/logout":                                      signedIn,
	"GET /repositories":                                      signedIn,
	"GET /projects":                                          signedIn,
	"GET /cloud-accounts":                                    signedIn,
	"GET /projects/:project_id":                              "read-only" + onPart,
	"GET /repositories/:repo_id/map":                         "read-only" + onPart,
	"GET /projects/:project_id/locks":                        "read-only" + onPart,
	"GET /repositories/:repo_id/jobs":                        "read-only" + onPart,
	"GET /operations/:operation_id":                          "read-only" + onApp,
	"POST /operations/:operation_id/confirm":                 "approver" + onApp,
	"POST /operations/:operation_id/discard":                 "approver" + onApp,
	"GET /repositories/:repo_id/branches":                    "read-only" + onPart,
	"GET /repositories/:repo_id/operations":                  "read-only" + onPart,
	"GET /repositories/:repo_id/rollouts":                    "read-only" + onPart,
	"GET /repositories/:repo_id/protection":                  "read-only" + onProject,
	"POST /repositories/:repo_id/refresh":                    "member" + onPart,
	"POST /repositories/:repo_id/refresh?application=ecr@qa": "member" + onApp,
	"POST /repositories/:repo_id/refresh?application=ecr@qa&application=vpc@qa": "member" + onGroup,
	"POST /repositories/:repo_id/refresh?group=qa":                              "member" + onPart,
	"POST /repositories/:repo_id/refresh?group=qa&group=prod":                   "member" + onProject,
	"POST /repositories/:repo_id/refresh?manifests=true":                        "member" + onPart,
	"POST /repositories/:repo_id/refresh?force=true":                            "approver" + onProject,
	"POST /repositories/:repo_id/operations/plan":                               "member" + onApp,
	"POST /repositories/:repo_id/jobs/:job/run":                                 "approver" + onPart,
	"POST /rollouts/:rollout_id/items/:application/retry":                       "approver" + onApp,

	"POST /repositories/:repo_id/operations/apply":         adminOnly,
	"POST /repositories/:repo_id/operations/destroy":       adminOnly,
	"PUT /rollouts/:rollout_id/order":                      adminOnly,
	"POST /rollouts/:rollout_id/items/:application/pause":  adminOnly,
	"POST /rollouts/:rollout_id/items/:application/resume": adminOnly,
	"PUT /projects/:project_id/locks/:scope/:name":         adminOnly,
	"DELETE /projects/:project_id/locks/:scope/:name":      adminOnly,
	"POST /projects":                                             adminOnly,
	"PUT /projects/:project_id":                                  adminOnly,
	"DELETE /projects/:project_id":                               adminOnly,
	"PUT /projects/:project_id/groups/:group/cloud-account":      adminOnly,
	"DELETE /projects/:project_id/groups/:group/cloud-account":   adminOnly,
	"GET /repositories/available":                                adminOnly,
	"POST /repositories/connect":                                 adminOnly,
	"POST /repositories/:repo_id/sync":                           adminOnly,
	"PUT /repositories/:repo_id/cloud-accounts":                  adminOnly,
	"GET /admin/users":                                           adminOnly,
	"DELETE /admin/users/:user_id":                               adminOnly,
	"GET /admin/permissions":                                     adminOnly,
	"PUT /admin/permissions":                                     adminOnly,
	"DELETE /admin/permissions/:permission_id":                   adminOnly,
	"POST /admin/permissions/refresh":                            adminOnly,
	"GET /admin/scopes":                                          adminOnly,
	"GET /admin/invitations":                                     adminOnly,
	"POST /admin/invitations":                                    adminOnly,
	"DELETE /admin/invitations/:invitation_id":                   adminOnly,
	"GET /integrations/github":                                   adminOnly,
	"POST /integrations/github/installations":                    adminOnly,
	"DELETE /integrations/github/installations/:installation_id": adminOnly,
	"POST /cloud-accounts":                                       adminOnly,
	"PUT /cloud-accounts/:account_id":                            adminOnly,
	"POST /cloud-accounts/:account_id/verify":                    adminOnly,
	"DELETE /cloud-accounts/:account_id":                         adminOnly,
}

// Every route with every kind of permission. Needs a Postgres:
// TOWERCRANE_TEST_DB=1 with DB_* pointing at a test database.
func TestRoutePermissions(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	t.Setenv("JWT_SECRET", strings.Repeat("k", 40))
	t.Setenv("TOWERCRANE_POLL_INTERVAL", "0")
	t.Setenv("TOWERCRANE_RUNNER", "local")
	t.Setenv("TOWERCRANE_ADMINS", "")
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("WORKSPACE_DIR", t.TempDir())
	gin.SetMode(gin.TestMode)

	database, err := db.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	unlock, err := db.LockSchema(database)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	users, repos := db.NewUserStore(database), db.NewRepositoryStore(database)
	projects, ops, rollouts := db.NewProjectStore(database, repos), db.NewOperationStore(database), db.NewRolloutStore(database)
	for _, s := range []interface{ CreateTables() error }{users, repos, projects, ops, db.NewIntegrationStore(database), rollouts, db.NewJobStore(database)} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}

	person := func(name string, grants ...auth.Grant) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := database.Exec(`INSERT INTO users (id, email, name, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`,
			id, id+"@test.invalid", name, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := users.SetPermissions(id, grants, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	admin := person("admin", auth.Grant{Role: auth.RoleAdmin})
	repo, err := repos.CreateRepository(&models.Repository{Name: "platform", FullName: "zz-test/routes-" + uuid.NewString()[:8],
		URL: "https://github.invalid/zz/platform", Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: admin, InstallationID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.Create(repo.ID, "platform", manifest.Layout{}); err != nil {
		t.Fatal(err)
	}
	in := func(group, app string) auth.Scope {
		return auth.Scope{Project: repo.ID, Group: group, Application: app}
	}
	// key: "<role>/<where>"
	people := map[string]string{"admin/all": admin, "none/": person("none"),
		"approver/elsewhere": person("elsewhere", auth.Grant{Role: auth.RoleApprover, Scope: auth.Scope{Project: uuid.NewString()}}),
		"approver/neighbour": person("neighbour", auth.Grant{Role: auth.RoleApprover, Scope: in("qa", "vpc")}),
	}
	for _, role := range []auth.Role{auth.RoleReadOnly, auth.RoleMember, auth.RoleApprover} {
		people[string(role)+"/all"] = person("x", auth.Grant{Role: role})
		people[string(role)+"/project"] = person("x", auth.Grant{Role: role, Scope: in("", "")})
		people[string(role)+"/group"] = person("x", auth.Grant{Role: role, Scope: in("qa", "")})
		people[string(role)+"/app"] = person("x", auth.Grant{Role: role, Scope: in("qa", "ecr")})
	}
	defer func() {
		time.Sleep(300 * time.Millisecond) // operations started below end on their own
		for _, q := range []string{`DELETE FROM rollouts WHERE repository_id = $1`, `DELETE FROM operations WHERE repository_id = $1`,
			`DELETE FROM projects WHERE repository_id = $1`, `DELETE FROM repositories WHERE id = $1`} {
			if _, err := database.Exec(q, repo.ID); err != nil {
				t.Log(err)
			}
		}
		for _, id := range people {
			database.Exec(`DELETE FROM permissions WHERE user_id = $1`, id)
			database.Exec(`DELETE FROM users WHERE id = $1`, id)
		}
	}()
	operation := func(app string) string {
		t.Helper()
		op := &db.Operation{RepositoryID: repo.ID, UserID: admin, Type: "plan", Status: "failed", Application: app, Environment: app}
		if err := ops.Create(op); err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	opID := operation("ecr@qa")
	operation("vpc@qa")
	operation("ecr@prod")
	rollout := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "abc", Items: []*db.RolloutItem{
		{Application: "vpc@qa", Status: db.ItemFailed},
		{Application: "ecr@qa", Position: 1, DependsOn: []string{"vpc@qa"}, Status: db.ItemSkipped, Message: "Skipped: its dependency vpc@qa ended as failed"},
		{Application: "ecr@prod", Position: 2, Status: db.ItemUnchanged}}}
	if err := rollouts.Create(rollout); err != nil {
		t.Fatal(err)
	}
	rollouts.SetStatus(rollout.ID, "superseded") // a retry is refused after the check

	router := gin.New()
	SetupRoutes(router, database, nil)
	call := func(who, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		if who != "" {
			token, _, err := auth.GenerateJWT(&auth.User{ID: people[who]})
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	for _, r := range router.Routes() {
		if _, ok := routeRules[r.Method+" "+strings.TrimPrefix(r.Path, "/api/v1")]; !ok {
			t.Errorf("%s %s has no rule in routeRules: say who may use it", r.Method, r.Path)
		}
	}
	fill := strings.NewReplacer(":repo_id", repo.ID, ":project_id", repo.ID, ":operation_id", opID, ":rollout_id", rollout.ID,
		":application", "ecr@qa", ":job", "none", ":user_id", uuid.NewString(), ":group", "qa", ":permission_id", uuid.NewString(),
		":invitation_id", uuid.NewString(), ":installation_id", "1", ":account_id", uuid.NewString())
	for route, rule := range routeRules {
		if rule == public {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		path = fill.Replace(path)
		body := fmt.Sprintf(`{"repository_id":%q,"application":"ecr@qa","action":"apply"}`, repo.ID)
		if w := call("", method, path, body); w.Code != 401 {
			t.Errorf("%s without a session = %d", route, w.Code)
		}
		if route == "POST /auth/logout" {
			continue // would end the sessions of the test
		}
		for who := range people {
			role, where, _ := strings.Cut(who, "/")
			sees := slices.Contains([]string{"all", "project", "group", "app"}, where)
			if strings.HasSuffix(rule, onPart) && where == "neighbour" {
				sees = true
			}
			if role == "admin" && rule == adminOnly && method != "GET" {
				continue // it would really do it
			}
			w := call(who, method, path, body)
			denied := w.Code == 403 || (w.Code == 404 && strings.Contains(w.Body.String(), "not found"))
			if route == "POST /repositories/:repo_id/jobs/:job/run" || route == "GET /repositories/:repo_id/jobs" {
				// GitHub isn't there: a 502 means the request got past the check.
				denied = w.Code != 502
			}
			switch {
			case rule == adminOnly:
				if role == "admin" {
					if w.Code == 403 {
						t.Errorf("%s as %s = 403", route, who)
					}
				} else if w.Code != 403 {
					t.Errorf("%s as %s = %d %s, want 403", route, who, w.Code, w.Body)
				}
			case rule == signedIn:
				if w.Code != 200 {
					t.Errorf("%s as %s = %d %s", route, who, w.Code, w.Body)
				}
			default:
				needs, scope, _ := strings.Cut(rule, " ")
				ok := role == "admin" || (sees && auth.Role(role).AtLeast(auth.Role(needs)))
				if " "+scope == onProject && where != "all" && where != "project" {
					ok = false
				}
				if " "+scope == onGroup && where == "app" {
					ok = false
				}
				if ok == denied {
					t.Errorf("%s as %s = %d %s, allowed should be %v", route, who, w.Code, w.Body, ok)
				}
				if !sees && (where != "neighbour" || strings.HasSuffix(rule, onApp)) && w.Code != 404 {
					t.Errorf("%s as %s = %d: what they can't see must not exist", route, who, w.Code)
				}
			}
		}
	}

	// What the lists show.
	apps := func(who, path, list string) []string {
		t.Helper()
		var out map[string][]struct{ Application string }
		w := call(who, "GET", path, "")
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
		names := []string{}
		for _, o := range out[list] {
			if !slices.Contains(names, o.Application) {
				names = append(names, o.Application)
			}
		}
		slices.Sort(names)
		return names
	}
	for who, want := range map[string]string{"read-only/app": "ecr@qa", "member/group": "ecr@qa vpc@qa", "approver/project": "ecr@prod ecr@qa vpc@qa", "approver/neighbour": "vpc@qa"} {
		if got := strings.Join(apps(who, "/repositories/"+repo.ID+"/operations", "operations"), " "); got != want {
			t.Errorf("operations of %s = %s, want %s", who, got, want)
		}
	}
	w := call("read-only/app", "GET", "/repositories/"+repo.ID+"/rollouts", "")
	if body := w.Body.String(); strings.Contains(body, "vpc") || strings.Contains(body, "prod") || !strings.Contains(body, `"hidden_items":2`) ||
		!strings.Contains(body, "its dependency another Application ended as failed") {
		t.Errorf("rollout names what they can't see: %s", body)
	}
	for who, want := range map[string]bool{"none/": false, "approver/elsewhere": false, "read-only/app": true, "admin/all": true} {
		for _, path := range []string{"/projects", "/repositories"} {
			if got := strings.Contains(call(who, "GET", path, "").Body.String(), repo.ID); got != want {
				t.Errorf("%s of %s has the project = %v", path, who, got)
			}
		}
	}
	// The body can't point to another Application or project than the check.
	for body, code := range map[string]int{
		`{"repository_id":"` + uuid.NewString() + `","application":"ecr@qa"}`: 400,
		`{"repository_id":"` + repo.ID + `","application":"vpc@qa"}`:          404,
		`{"repository_id":"` + repo.ID + `","application":"ecr"}`:             404,
	} {
		if w := call("member/app", "POST", "/repositories/"+repo.ID+"/operations/plan", body); w.Code != code {
			t.Errorf("plan %s = %d %s, want %d", body, w.Code, w.Body, code)
		}
	}
	// Permissions through the API.
	ana := `"user_id":"` + people["member/app"] + `"`
	for body, code := range map[string]int{
		`{` + ana + `,"role":"member","project_id":"` + repo.ID + `"}`: 200,
		`{"role":"approver"}`:                                                       400,
		`{` + ana + `,"role":"root"}`:                                               400,
		`{` + ana + `,"role":"admin","project_id":"` + repo.ID + `"}`:               400,
		`{` + ana + `,"role":"member","groups":["qa"]}`:                             400,
		`{` + ana + `,"role":"member","project_id":"` + repo.ID + `","group":"qa"}`: 400, // not a field: it would be the whole project
		`{` + ana + `,"role":"member","project_id":"` + uuid.NewString() + `"}`:     400,
		`{"user_id":"` + uuid.NewString() + `","role":"member"}`:                    404,
		`{` + ana + `,"team":"acme/x","role":"member"}`:                             400,
	} {
		if w := call("admin/all", "PUT", "/admin/permissions", body); w.Code != code {
			t.Errorf("permission %s = %d %s, want %d", body, w.Code, w.Body, code)
		}
	}
	// What a project gives to a team only changes in its manifest.
	if err := users.SetProjectTeams(repo.ID, []auth.Grant{{Team: "acme/infra", Role: auth.RoleMember}}); err != nil {
		t.Fatal(err)
	}
	perms, _ := users.ListPermissions()
	for _, p := range perms {
		if p.Team == "acme/infra" && p.Project == repo.ID {
			if w := call("admin/all", "DELETE", "/admin/permissions/"+p.ID, ""); w.Code != 409 {
				t.Errorf("team permission deleted: %d", w.Code)
			}
		}
	}
	users.SetProjectTeams(repo.ID, nil)
	// Removing a person ends their session at once.
	if w := call("admin/all", "DELETE", "/admin/users/"+people["approver/neighbour"], ""); w.Code != 204 {
		t.Fatalf("remove = %d %s", w.Code, w.Body)
	}
	if w := call("approver/neighbour", "GET", "/user", ""); w.Code != 401 {
		t.Errorf("removed and still in: %d", w.Code)
	}
	if w := call("admin/all", "DELETE", "/admin/users/"+admin, ""); w.Code != 409 {
		t.Errorf("removed themselves: %d", w.Code)
	}
}

func TestPlaces(t *testing.T) {
	p := projectScope{ID: "p", Name: "platform", Groups: []string{"qa", "prod"}, Applications: []applicationScope{
		{"ecr", "qa"}, {"ecr", "prod"}, {"vpc", "qa"}, {"dns", ""},
	}}
	for _, c := range []struct {
		groups, applications []string
		want                 string
	}{
		{nil, nil, "/"},
		{[]string{"qa", "prod"}, nil, "qa/ prod/"},
		{[]string{"qa", "qa"}, nil, "qa/"},
		{nil, []string{"ecr", "dns"}, "qa/ecr prod/ecr /dns"},
		{[]string{"qa"}, []string{"ecr", "vpc"}, "qa/ecr qa/vpc"},
		{[]string{"prod"}, []string{"ecr", "vpc"}, `no Application "vpc" in prod of platform`},
		{[]string{"dev"}, nil, `no group "dev" in platform`},
		{[]string{"dev"}, []string{"ecr"}, `no group "dev" in platform`},
		{nil, []string{"rds"}, `no Application "rds" in platform`},
	} {
		grants, err := p.grants(auth.RoleMember, places{"p", c.groups, c.applications})
		got := []string{}
		for _, g := range grants {
			got = append(got, g.Group+"/"+g.Application)
		}
		if err != nil {
			got = []string{err.Error()}
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%v %v = %q, want %q", c.groups, c.applications, s, c.want)
		}
	}
}

func TestVisiblePart(t *testing.T) {
	head := "apiVersion: towercrane.io/v1alpha1\n"
	files := map[string]string{}
	for _, g := range []string{"qa", "prod"} {
		files["groups/"+g+".yaml"] = head + "kind: Group\nmetadata:\n  name: " + g + "\nspec:\n  cloudAccount: a\n"
	}
	for _, a := range []string{"ecr", "vpc"} {
		files[a+".yaml"] = head + "kind: Application\nmetadata:\n  name: " + a + "\nspec:\n  groups: [qa, prod]\n  source:\n    path: " + a + "\n"
	}
	all := manifest.LoadIn(files, manifest.Layout{})
	if len(all.Errors) > 0 || len(all.Apps) != 4 {
		t.Fatalf("%v %d", all.Errors, len(all.Apps))
	}
	show := func(s auth.Scope) string {
		part := visiblePart(all, auth.Access{Grants: []auth.Grant{{Role: auth.RoleReadOnly, Scope: s}}}, "p")
		var out []string
		for _, a := range part.Apps {
			out = append(out, a.Metadata.Name)
		}
		for _, g := range part.Groups {
			out = append(out, g.Metadata.Name)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	for want, s := range map[string]auth.Scope{
		"ecr@qa qa":        {Project: "p", Group: "qa", Application: "ecr"},
		"ecr@qa qa vpc@qa": {Project: "p", Group: "qa"},
		"":                 {Project: "other"},
	} {
		if got := show(s); got != want {
			t.Errorf("%+v sees %q, want %q", s, got, want)
		}
	}

	catalog := []projectScope{{ID: "p", Name: "platform", Known: true, Groups: []string{"qa"}, Applications: []applicationScope{{"ecr", "qa"}}}}
	for want, s := range map[string]auth.Scope{
		"":                                  {Project: "p", Group: "qa", Application: "ecr"},
		"no group prod in platform":         {Project: "p", Group: "prod"},
		"no Application vpc@qa in platform": {Project: "p", Group: "qa", Application: "vpc"},
		"this project no longer exists":     {Project: "gone"},
	} {
		if got := missing(catalog, s); got != want {
			t.Errorf("missing(%+v) = %q, want %q", s, got, want)
		}
	}
}
