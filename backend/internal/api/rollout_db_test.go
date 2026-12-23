package api

import (
	"os"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// A restart in the middle of a rollout: it ends instead of running forever.
func TestResumeRollouts(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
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
	ops, store := db.NewOperationStore(database), db.NewRolloutStore(database)
	for _, s := range []interface{ CreateTables() error }{users, repos, ops, db.NewIntegrationStore(database), store} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	owner := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, created_at, updated_at) VALUES ($1, $2, $3, $3)`, owner, owner+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	repo, err := repos.CreateRepository(&models.Repository{Name: "r", FullName: "zz-test/resume-" + uuid.NewString()[:8], URL: "https://github.invalid/r",
		Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: owner, InstallationID: 7})
	if err != nil {
		t.Fatal(err)
	}
	r := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "abc", Items: []*db.RolloutItem{
		{Application: "vpc", Status: db.ItemPlanning}, {Application: "web", Position: 1, Status: db.ItemWaiting, DependsOn: []string{"vpc"}},
	}}
	if err := store.Create(r); err != nil {
		t.Fatal(err)
	}
	if err := store.FailInterrupted(); err != nil {
		t.Fatal(err)
	}
	NewRolloutEngine(&OperationHandler{operationStore: ops}, store, repos).Resume()
	for i := 0; ; i++ {
		got, err := store.Get(r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == "done" && got.Items[0].Status == db.ItemFailed && got.Items[1].Status == db.ItemSkipped {
			return
		}
		if i == 50 {
			t.Fatalf("rollout %s: %+v %+v", got.Status, got.Items[0], got.Items[1])
		}
		time.Sleep(50 * time.Millisecond)
	}
}
