package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// Needs a Postgres: TOWERCRANE_TEST_DB=1 with DB_* pointing at a test database.
func TestCheckStateAgainstHistory(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	database, err := db.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	unlock, err := db.LockSchema(database) // test packages share the database
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	repos := db.NewRepositoryStore(database)
	ops := db.NewOperationStore(database)
	projects := db.NewProjectStore(database, repos)
	for _, s := range []interface{ CreateTables() error }{db.NewUserStore(database), repos, ops, projects} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, name, created_at, updated_at) VALUES ($1, $2, 'state-test', $3, $3)`,
		user, user+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM users WHERE id = $1`, user)
	repo, err := repos.CreateRepository(&models.Repository{Name: "infra", FullName: "zz-test/infra-" + uuid.NewString()[:8],
		URL: "https://github.com/zz-test/infra", Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM repositories WHERE id = $1`, repo.ID)
	defer database.Exec(`DELETE FROM operations WHERE repository_id = $1`, repo.ID)
	defer database.Exec(`DELETE FROM projects WHERE repository_id = $1`, repo.ID)

	oh := &OperationHandler{operationStore: ops, repositoryStore: repos, projects: projects}
	files := map[string]string{}
	for _, g := range []string{"sandbox", "prod"} {
		files[".towercrane/groups/"+g+".yaml"] = "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: " + g + "\nspec:\n  cloudAccount: a\n"
	}
	files[".towercrane/vpc.yaml"] = "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: vpc\nspec:\n  groups: [sandbox, prod]\n  source:\n    path: vpc\n"

	clone := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", clone).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	if err := os.MkdirAll(filepath.Join(clone, "vpc"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A "tofu" whose init records $BACKEND, like the real one.
	bin := filepath.Join(t.TempDir(), "tofu")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nmkdir -p .terraform\n[ -z \"$BACKEND\" ] || echo \"$BACKEND\" > .terraform/terraform.tfstate\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOWERCRANE_TOFU_BIN", bin)
	s3 := func(key string) string {
		return `{"backend":{"type":"s3","config":{"bucket":"b","key":"` + key + `","secret_key":"hush"}}}`
	}
	run := func(typ, app, backend string, emergency bool, status string) (*db.Operation, error) {
		t.Helper()
		op := &db.Operation{RepositoryID: repo.ID, UserID: user, Type: typ, Status: "running", Application: app,
			Environment: "vpc", CommitSHA: "abc", Emergency: emergency}
		if err := ops.Create(op); err != nil {
			t.Fatal(err)
		}
		ws := &appWorkspace{App: manifest.Load(files).ByName(app), Files: files, CodePath: clone, Code: repo}
		e := iac.NewExecutor(iac.ExecutorConfig{RepoPath: clone, WorkingDir: "vpc", Env: []string{"BACKEND=" + backend, "PATH=" + os.Getenv("PATH")}})
		defer e.Close()
		err := oh.checkState(op, ws, e, oh.liveLogFor(op))
		if err != nil {
			status = "failed"
		}
		ops.Complete(op.ID, status, "", "")
		return op, err
	}
	ok := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	blocked := func(what, want string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: want %q, got %v", what, want, err)
		}
	}

	op, err := run("apply", "vpc@sandbox", s3("sandbox"), false, "success")
	ok("first apply", err)
	if op.StateLocation != "s3 bucket=b key=sandbox" {
		t.Fatalf("location = %q", op.StateLocation)
	}

	// Another instance on the same state, an emergency included.
	_, err = run("plan", "vpc@prod", s3("sandbox"), false, "success")
	blocked("shared state", "vpc@prod would use the state of vpc@sandbox", err)
	_, err = run("apply", "vpc@prod", s3("sandbox"), true, "success")
	blocked("shared state in an emergency", "would use the state of vpc@sandbox", err)
	_, err = run("apply", "vpc@prod", s3("prod"), false, "success")
	ok("its own state", err)

	// The state moved: blocked until an emergency apply accepts it.
	for _, typ := range []string{"plan", "apply", "destroy"} {
		_, err = run(typ, "vpc@prod", s3("moved"), false, "success")
		blocked(typ+" after a move", "moved since its last apply", err)
	}
	_, err = run("plan", "vpc@prod", "", false, "success")
	blocked("the backend was removed", "moved since its last apply", err)
	_, err = run("apply", "vpc@prod", s3("moved"), true, "success")
	ok("emergency apply", err)
	_, err = run("plan", "vpc@prod", s3("moved"), false, "success")
	ok("new baseline", err)

	// A destroyed instance frees its state and may move; a failed apply
	// keeps it.
	_, err = run("destroy", "vpc@sandbox", s3("sandbox"), false, "success")
	ok("destroy", err)
	_, err = run("apply", "vpc@sandbox", "", false, "failed")
	ok("local state", err)
	used, err := ops.ListStateLocations(repo.ID)
	if err != nil || used["vpc@prod"] != "s3 bucket=b key=moved" || used["vpc@sandbox"] != "local "+repo.FullName+"/vpc/terraform.tfstate" {
		t.Fatalf("in use = %v %v", used, err)
	}

	// Local state in git: updating the clone would bring back an old one.
	if err := os.WriteFile(filepath.Join(clone, "vpc/terraform.tfstate"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = run("plan", "vpc@sandbox", "", false, "success")
	ok("local state outside git", err)
	if out, err := exec.Command("git", "-C", clone, "add", "vpc/terraform.tfstate").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	_, err = run("plan", "vpc@sandbox", "", true, "success")
	blocked("state in git", "is committed to git", err)

	// Claiming a commit says which one came before, once.
	for _, c := range []struct {
		sha, previous string
		claimed       bool
	}{{"c1", "", true}, {"c1", "", false}, {"c2", "c1", true}} {
		claimed, previous, err := repos.ClaimCommit(repo.ID, c.sha)
		if err != nil || claimed != c.claimed || previous != c.previous {
			t.Fatalf("claim %s = %v %q %v", c.sha, claimed, previous, err)
		}
	}
}
