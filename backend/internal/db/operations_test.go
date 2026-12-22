package db

import (
	"os"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// Needs a Postgres: TOWERCRANE_TEST_DB=1 with DB_* pointing at a test database.
func TestOperationStateLocation(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	database, err := Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	unlock, err := LockSchema(database) // test packages share the database
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := NewUserStore(database).CreateTables(); err != nil {
		t.Fatal(err)
	}
	repos := NewRepositoryStore(database)
	if err := repos.CreateTables(); err != nil {
		t.Fatal(err)
	}
	s := NewOperationStore(database)
	if err := s.CreateTables(); err != nil {
		t.Fatal(err)
	}
	user := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, name, created_at, updated_at) VALUES ($1, $2, 'op-test', $3, $3)`,
		user, user+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM users WHERE id = $1`, user)
	r, err := repos.CreateRepository(&models.Repository{Name: "ops", FullName: "zz-test/ops-" + uuid.NewString()[:8],
		URL: "https://github.com/zz-test/ops", Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(),
		ConnectedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	repo := r.ID
	defer database.Exec(`DELETE FROM repositories WHERE id = $1`, repo)
	defer database.Exec(`DELETE FROM operations WHERE repository_id = $1`, repo)

	op := &Operation{RepositoryID: repo, UserID: user, Type: "apply", Status: "running",
		Environment: "vpc", Application: "vpc@prod", CommitSHA: "abc"}
	if err := s.Create(op); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStateLocation(op.ID, "s3 bucket=b key=k"); err != nil {
		t.Fatal(err)
	}
	if err := s.Complete(op.ID, "success", "", ""); err != nil {
		t.Fatal(err)
	}
	last, err := s.GetLastApplyOrDestroy(repo, "vpc@prod")
	if err != nil || last.StateLocation != "s3 bucket=b key=k" {
		t.Fatalf("last = %+v, %v", last, err)
	}

	// Each commit comes with its repository; before the code's is known (or
	// in older operations) only the manifests' is.
	if last.CommitSHA != "abc" || last.ConfigRepo != r.FullName || last.SourceRepo != "" {
		t.Fatalf("manifests' commit: %+v", last)
	}
	if err := s.UpdateSourceCommit(op.ID, "zz-test/code", "def"); err != nil {
		t.Fatal(err)
	}
	byApp, err := s.GetByID(op.ID)
	if err != nil || byApp.SourceRepo != "zz-test/code" || byApp.SourceCommitSHA != "def" || byApp.ConfigRepo != r.FullName {
		t.Fatalf("code's commit: %+v %v", byApp, err)
	}
	rollouts := NewRolloutStore(database)
	if err := rollouts.CreateTables(); err != nil {
		t.Fatal(err)
	}
	ro := &Rollout{RepositoryID: repo, CommitSHA: "abc", Items: []*RolloutItem{{Application: "vpc@prod", SourceSHA: "def", SourceRepo: "zz-test/code"}}}
	if err := rollouts.Create(ro); err != nil {
		t.Fatal(err)
	}
	got, err := rollouts.Get(ro.ID)
	if err != nil || got.ConfigRepo != r.FullName || got.Items[0].SourceRepo != "zz-test/code" || got.Items[0].SourceSHA != "def" {
		t.Fatalf("rollout: %+v %v", got, err)
	}
}
