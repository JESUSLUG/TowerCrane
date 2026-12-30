// Package harness starts a whole TowerCrane to test it from the outside, the
// way people use it: a commit is merged, TowerCrane plans it with the real
// OpenTofu, someone says "yes", and AWS (Floci, a local emulator) changes.
// Only GitHub is fake: its answers come from git repositories on disk.
//
// backend/e2e/run.sh starts what it needs (Postgres and Floci) and runs it.
package harness

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/api"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/gin-gonic/gin"
)

const (
	// AdminEmail and AdminPassword sign in to the TowerCrane of the tests.
	AdminEmail    = "e2e@example.com"
	AdminPassword = "e2e-only-password"

	database   = "towercrane_e2e"
	setupToken = "e2e-setup-token"
	owner      = "e2e"
	// How long a plan or an apply may take.
	patience = 3 * time.Minute
)

// T is what the harness needs from a test; the web server has its own.
type T interface {
	Helper()
	Fatalf(format string, args ...any)
	Logf(format string, args ...any)
}

// Env is a running TowerCrane.
type Env struct {
	URL       string // of its API
	floci     string
	dir       string
	scenarios embed.FS
	repos     *db.RepositoryStore
	admin     string // user ID
	token     string
}

// Start runs TowerCrane on addr, with its first admin and a cloud account
// ("floci"). It needs DB_* and FLOCI_ENDPOINT; dir is where it keeps files,
// and web the built frontend ("" without it).
func Start(addr, dir, web string, scenarios embed.FS) (*Env, error) {
	if os.Getenv("DB_NAME") != database {
		return nil, fmt.Errorf("DB_NAME must be %s: this creates users and projects, so it never runs on another database", database)
	}
	e := &Env{floci: strings.TrimRight(os.Getenv("FLOCI_ENDPOINT"), "/"), dir: dir, scenarios: scenarios}
	if e.floci == "" {
		return nil, errors.New("FLOCI_ENDPOINT is not set")
	}
	for name, value := range map[string]string{
		"JWT_SECRET":                "e2e-only-secret-0123456789-abcdefghijklmnop",
		"TOWERCRANE_ENCRYPTION_KEY": "ZTJlLW9ubHkta2V5LTAxMjM0NTY3ODktYWJjZGVmZ2g=",
		"TOWERCRANE_SETUP_TOKEN":    setupToken,
		"TOWERCRANE_POLL_INTERVAL":  "0", // each test refreshes when it merges
		"TOWERCRANE_ENGINES":        "opentofu",
		"TOWERCRANE_RUNNER":         "local",
		"TOWERCRANE_ADMINS":         "",
		"GITHUB_APP_ID":             "",
		"WORKSPACE_DIR":             filepath.Join(dir, "workspaces"),
	} {
		os.Setenv(name, value)
	}
	time.Local = time.UTC // like the server (cmd/main.go)
	http.DefaultTransport = &gitHub{dir: filepath.Join(dir, "github"), next: http.DefaultTransport}

	conn, err := db.Connect()
	if err != nil {
		return nil, err
	}
	users := db.NewUserStore(conn)
	e.repos = db.NewRepositoryStore(conn)
	for _, s := range []interface{ CreateTables() error }{users, e.repos, db.NewProjectStore(conn, e.repos), db.NewOperationStore(conn),
		db.NewIntegrationStore(conn), db.NewRolloutStore(conn), db.NewJobStore(conn), db.NewLockStore(conn)} {
		if err := s.CreateTables(); err != nil {
			return nil, err
		}
	}
	api.InitSetup(users)
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	api.SetupRoutes(router, conn, nil)
	if web != "" {
		router.NoRoute(func(c *gin.Context) {
			file := filepath.Join(web, filepath.Clean("/"+c.Request.URL.Path))
			if info, err := os.Stat(file); err != nil || info.IsDir() {
				file = filepath.Join(web, "index.html") // a page of the interface
			}
			c.File(file)
		})
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go http.Serve(listener, router)
	e.URL = "http://" + listener.Addr().String() + "/api/v1"

	if err := e.call("POST", "/setup", object{"setup_token": setupToken, "email": AdminEmail, "password": AdminPassword, "name": "E2E"}, nil); err != nil {
		return nil, fmt.Errorf("creating the first admin (is the database new?): %w", err)
	}
	var session struct {
		Token string `json:"token"`
	}
	if err := e.call("POST", "/auth/login-local", object{"email": AdminEmail, "password": AdminPassword}, &session); err != nil {
		return nil, err
	}
	e.token = session.Token
	admin, err := users.GetUserByEmail(AdminEmail)
	if err != nil {
		return nil, err
	}
	e.admin = admin.ID
	if err := e.AddCloudAccount("floci"); err != nil {
		return nil, err
	}
	return e, e.downloadProviders()
}

// AddCloudAccount adds Floci with a name.
func (e *Env) AddCloudAccount(name string) error {
	return e.call("POST", "/cloud-accounts", object{"name": name, "aws_account_id": "000000000000",
		"access_key_id": "test", "secret_access_key": "test", "region": "us-east-1", "endpoint_url": e.floci}, nil)
}

// downloadProviders fills the plugin cache once, so the operations that run
// at the same time don't all download the AWS provider.
func (e *Env) downloadProviders() error {
	if os.Getenv("TF_PLUGIN_CACHE_DIR") == "" {
		cache := filepath.Join(e.dir, "plugins")
		if err := os.MkdirAll(cache, 0o755); err != nil {
			return err
		}
		os.Setenv("TF_PLUGIN_CACHE_DIR", cache)
	}
	dir := filepath.Join(e.dir, "providers")
	if err := e.copy("scenarios/lambda", dir); err != nil {
		return err
	}
	cmd := exec.Command("tofu", "init", "-input=false", "-no-color", "-backend=false")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tofu init: %w\n%s", err, out)
	}
	return nil
}

func (e *Env) copy(from, to string) error {
	return fs.WalkDir(e.scenarios, from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dest := filepath.Join(to, filepath.FromSlash(strings.TrimPrefix(p, from)))
		if d.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		b, err := e.scenarios.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, b, 0o644)
	})
}

// call uses the API as the admin; out may be nil.
func (e *Env) call(method, path string, in, out any) error {
	body, _ := json.Marshal(in)
	req, err := http.NewRequest(method, e.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.token != "" {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, b)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// Project is a connected repository, with the code of scenarios/lambda and
// the manifests of its own scenario.
type Project struct {
	t    T
	env  *Env
	dir  string
	ID   string
	head string
}

// NewProject connects a repository with a scenario's files. Nothing is
// planned until Refresh.
func (e *Env) NewProject(t T, scenario string) *Project {
	t.Helper()
	p := &Project{t: t, env: e, dir: filepath.Join(e.dir, "github", owner, scenario)}
	p.must(e.copy("scenarios/lambda", filepath.Join(p.dir, "lambda")))
	p.must(e.copy("scenarios/"+scenario, filepath.Join(p.dir, ".towercrane")))
	p.git("init", "-q", "-b", "main")
	p.commit("Add " + scenario)
	full := owner + "/" + scenario
	repo, err := e.repos.CreateRepository(&models.Repository{Name: scenario, FullName: full, Owner: owner, URL: "file://" + p.dir,
		DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: e.admin})
	p.must(err)
	p.ID = repo.ID
	// Reads project.yaml, which creates the project.
	var read struct{ Problems []string }
	p.must(e.call("POST", "/admin/permissions/refresh", nil, &read))
	for _, problem := range read.Problems {
		if strings.HasPrefix(problem, full+":") {
			t.Fatalf("%s", problem)
		}
	}
	return p
}

func (p *Project) must(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatalf("%v", err)
	}
}

func (p *Project) git(args ...string) string {
	p.t.Helper()
	out, err := git(p.dir, args...)
	if err != nil {
		p.t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out)
}

func (p *Project) commit(title string) {
	p.t.Helper()
	p.git("add", "-A")
	p.git("-c", "user.name=E2E", "-c", "user.email=e2e@example.com", "commit", "-q", "-m", title)
	p.head = p.git("rev-parse", "HEAD")
}

// Edit replaces text in a file, for the next Merge. The text must be there
// exactly once.
func (p *Project) Edit(file, from, to string) {
	p.t.Helper()
	name := filepath.Join(p.dir, file)
	b, err := os.ReadFile(name)
	p.must(err)
	if n := strings.Count(string(b), from); n != 1 {
		p.t.Fatalf("%s has %q %d times, want once", file, from, n)
	}
	p.must(os.WriteFile(name, []byte(strings.Replace(string(b), from, to, 1)), 0o644))
}

// Remove deletes a file or a directory, for the next Merge.
func (p *Project) Remove(file string) {
	p.t.Helper()
	p.must(os.RemoveAll(filepath.Join(p.dir, file)))
}

// Merge commits the edits to the default branch, and refreshes.
func (p *Project) Merge(title string) {
	p.t.Helper()
	p.t.Logf("merge: %s", title)
	p.commit(title)
	p.Refresh()
}

// Revert undoes a merge that wasn't applied, and refreshes. The code is again
// the one of the last apply, so nothing is planned.
func (p *Project) Revert() {
	p.t.Helper()
	p.git("revert", "--no-commit", "HEAD")
	p.Merge("Revert the last change")
	if items := p.Items(); len(items) != 0 {
		p.t.Fatalf("the code is as it was applied, but it was planned: %+v", items)
	}
}

// Refresh is the button: TowerCrane reads the new commits now.
func (p *Project) Refresh() {
	p.t.Helper()
	p.must(p.env.call("POST", "/repositories/"+p.ID+"/refresh", nil, nil))
}

// Item is an Application in the rollout of the last merge.
type Item struct {
	Application string `json:"application"`
	Status      string `json:"status"`
	Message     string `json:"message"`
	PlanID      string `json:"plan_op_id"`
	ApplyID     string `json:"apply_op_id"`
}

// Items are the Applications of the rollout of the last merge.
func (p *Project) Items() map[string]Item {
	p.t.Helper()
	var list struct {
		Rollouts []struct {
			CommitSHA string `json:"commit_sha"`
			Items     []Item `json:"items"`
		} `json:"rollouts"`
	}
	p.must(p.env.call("GET", "/repositories/"+p.ID+"/rollouts", nil, &list))
	items := map[string]Item{}
	if len(list.Rollouts) > 0 && list.Rollouts[0].CommitSHA == p.head {
		for _, it := range list.Rollouts[0].Items {
			items[it.Application] = it
		}
	}
	return items
}

// Operation is a plan, an apply or a destroy.
type Operation struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Log        string `json:"log"`
	Error      string `json:"error"`
	PolicyNote string `json:"policy_note"`
}

func (p *Project) operation(id string) Operation {
	p.t.Helper()
	var op Operation
	if id != "" {
		p.must(p.env.call("GET", "/operations/"+id, nil, &op))
	}
	return op
}

// Wait waits until an Application of the last merge gets to a status, and
// returns its plan. It fails as soon as it ends in another one.
func (p *Project) Wait(app, status string) Operation {
	p.t.Helper()
	deadline := time.Now().Add(patience)
	for {
		it, planned := p.Items()[app]
		if !planned {
			p.t.Fatalf("%s is not in the rollout of the last merge, want it %s", app, status)
		}
		if it.Status == status {
			p.t.Logf("%s: %s", app, status)
			return p.operation(it.PlanID)
		}
		ended := it.Status == "awaiting_yes" || db.ItemFinished(it.Status)
		if ended || time.Now().After(deadline) {
			plan, apply := p.operation(it.PlanID), p.operation(it.ApplyID)
			p.t.Fatalf("%s is %q, want %q: %s\nplan: %s %s\n%s\napply: %s %s\n%s", app, it.Status, status, it.Message,
				plan.PolicyNote, plan.Error, plan.Log, apply.PolicyNote, apply.Error, apply.Log)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// Yes approves the plan an Application waits with, and waits for its apply.
func (p *Project) Yes(app string) {
	p.t.Helper()
	plan := p.Wait(app, "awaiting_yes")
	p.must(p.env.call("POST", "/operations/"+plan.ID+"/confirm", nil, nil))
	p.waitAfterYes(app)
}

func (p *Project) waitAfterYes(app string) {
	p.t.Helper()
	for deadline := time.Now().Add(patience); p.Items()[app].Status == "awaiting_yes" && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	p.Wait(app, "applied")
}

// No discards the plan an Application waits with.
func (p *Project) No(app string) {
	p.t.Helper()
	plan := p.Wait(app, "awaiting_yes")
	p.must(p.env.call("POST", "/operations/"+plan.ID+"/discard", nil, nil))
	for deadline := time.Now().Add(patience); p.Items()[app].Status == "awaiting_yes" && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	p.Wait(app, "discarded")
}

// Job is a Job as its page shows it.
type Job struct {
	Name    string `json:"name"`
	Up      bool   `json:"up"`
	Running bool   `json:"running"`
	Runs    []struct {
		Action  string `json:"action"`
		Trigger string `json:"trigger"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"runs"`
}

func (p *Project) Job(name string) Job {
	p.t.Helper()
	var list struct{ Jobs []Job }
	p.must(p.env.call("GET", "/repositories/"+p.ID+"/jobs", nil, &list))
	for _, j := range list.Jobs {
		if j.Name == name {
			return j
		}
	}
	p.t.Fatalf("there is no Job %s", name)
	return Job{}
}

// RunJob is "Run now" ("apply") and "Destroy now" ("destroy").
func (p *Project) RunJob(name, action string) {
	p.t.Helper()
	p.must(p.env.call("POST", "/repositories/"+p.ID+"/jobs/"+name+"/run", object{"action": action}, nil))
}

// WaitJob waits until a Job ended its nth run, and returns the Job.
func (p *Project) WaitJob(name string, n int) Job {
	p.t.Helper()
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
		if j := p.Job(name); len(j.Runs) >= n && !j.Running {
			if last := j.Runs[0]; last.Status != "success" {
				p.t.Fatalf("Job %s: %+v", name, last)
			}
			return j
		}
	}
	p.t.Fatalf("Job %s: run %d didn't end", name, n)
	return Job{}
}

// Lambda is a function as it is in AWS, not as TowerCrane says.
type Lambda struct {
	MemorySize  int
	Timeout     int
	Description string
	Environment struct{ Variables map[string]string }
}

// Lambda reads a function from Floci; nil when it doesn't exist.
func (e *Env) Lambda(t T, name string) *Lambda {
	t.Helper()
	resp, err := http.Get(e.floci + "/2015-03-31/functions/" + name + "/configuration")
	if err != nil {
		t.Fatalf("%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	f := &Lambda{}
	if err := json.NewDecoder(resp.Body).Decode(f); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("reading %s from Floci: %d %v", name, resp.StatusCode, err)
	}
	return f
}
