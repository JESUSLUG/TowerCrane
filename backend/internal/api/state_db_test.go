package api

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// Needs a Postgres: TOWERCRANE_TEST_DB=1 with DB_* pointing at a test database.
func TestPrepareStateAgainstHistory(t *testing.T) {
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
	workspace := func(bucket string) *appWorkspace {
		files := stateFixture("  state:\n    backend: s3\n    config:\n      bucket: "+bucket+"\n", "terraform {\n  backend \"s3\" {}\n}\n")
		res := manifest.Load(files)
		return &appWorkspace{App: res.ByName("vpc@prod"), Files: files}
	}
	run := func(typ, bucket string, emergency bool, status string) (*db.Operation, *stateSetup, error) {
		t.Helper()
		op := &db.Operation{RepositoryID: repo.ID, UserID: user, Type: typ, Status: "running", Application: "vpc@prod",
			Environment: "vpc", CommitSHA: "abc", Emergency: emergency}
		if err := ops.Create(op); err != nil {
			t.Fatal(err)
		}
		setup, err := oh.prepareState(op, workspace(bucket))
		if err == nil {
			ops.Complete(op.ID, status, "", "")
		} else {
			ops.Complete(op.ID, "failed", "", err.Error())
		}
		return op, setup, err
	}

	// No project row: the repository's own name stands in for {project}.
	_, setup, err := run("apply", "tf-a", false, "success")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(setup.BackendConfig, " "), "key=infra/prod/vpc/terraform.tfstate") {
		t.Fatalf("without a project: %v", setup.BackendConfig)
	}

	// The bucket changed: the state moved, blocked (plan and apply).
	for _, typ := range []string{"plan", "apply", "destroy"} {
		if _, _, err := run(typ, "tf-b", false, "success"); err == nil || !strings.Contains(err.Error(), "moved since its last apply") {
			t.Fatalf("%s after a move: want blocked, got %v", typ, err)
		}
	}
	// A plan that failed doesn't count; an emergency apply accepts the new place.
	if _, _, err := run("apply", "tf-b", true, "success"); err != nil {
		t.Fatalf("emergency apply must accept the new location: %v", err)
	}
	if _, _, err := run("plan", "tf-b", false, "success"); err != nil {
		t.Fatalf("after the emergency apply the new location is the baseline: %v", err)
	}
	// After a destroy nothing is left in the old state: moving is fine.
	if _, _, err := run("destroy", "tf-b", false, "success"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("apply", "tf-c", false, "success"); err != nil {
		t.Fatalf("after a destroy the state may move: %v", err)
	}
	last, err := ops.GetLastApplyOrDestroy(repo.ID, "vpc@prod")
	if err != nil || last.StateLocation != "s3 bucket=tf-c key=infra/prod/vpc/terraform.tfstate" {
		t.Fatalf("recorded = %+v %v", last, err)
	}

	// With a project, {project} is its name (here a rename would move the
	// state: blocked like any move).
	if err := projects.Create(repo.ID, "acme", manifest.DefaultLayout()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("plan", "tf-c", false, "success"); err == nil || !strings.Contains(err.Error(), "acme/prod/vpc") {
		t.Fatalf("a project name change moves the default key and must be blocked, got %v", err)
	}
}
