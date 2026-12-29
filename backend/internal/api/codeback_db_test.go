package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// The code of an Application is deleted and then restored exactly as it was
// last applied, while its destroy hasn't ended: nothing changed since that
// apply, but a new rollout has to replace the one that was destroying it.
// Needs a Postgres: TOWERCRANE_TEST_DB=1.
func TestCodeBackBeforeItsDestroy(t *testing.T) {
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
	users, repos, integrations := db.NewUserStore(database), db.NewRepositoryStore(database), db.NewIntegrationStore(database)
	ops, store, projects := db.NewOperationStore(database), db.NewRolloutStore(database), db.NewProjectStore(database, repos)
	for _, s := range []interface{ CreateTables() error }{users, repos, ops, integrations, store, projects} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, created_at, updated_at) VALUES ($1, $2, $3, $3)`, user, user+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM users WHERE id = $1`, user)

	// GitHub: applied -> deleted (without vpc's code) -> restored (as applied).
	app := func(name, spec string) string {
		return "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: " + name + "\nspec:\n  source:\n    path: " + name + "\n" + spec
	}
	dir := strings.TrimSuffix(manifest.DefaultLayout().Dir, "/")
	files := map[string]string{
		dir + "/vpc.yaml": app("vpc", ""),
		dir + "/web.yaml": app("web", "  syncPolicy:\n    dependsOn: [vpc]\n"),
		"vpc/main.tf":     "# vpc\n",
		"web/main.tf":     "# web\n",
	}
	head := ""
	real := http.DefaultTransport
	defer func() { http.DefaultTransport = real }()
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		answer := func(status int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
		asJSON := func(v any) (*http.Response, error) {
			b, _ := json.Marshal(v)
			return answer(200, string(b))
		}
		type obj = map[string]any
		_, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/repos/zz-test/"), "/")
		switch {
		case strings.HasPrefix(rest, "branches/"):
			return asJSON(obj{"name": "main", "commit": obj{"sha": head}})
		case strings.HasPrefix(rest, "git/trees/"):
			entries := []obj{}
			for p := range files {
				if head != "deleted" || p != "vpc/main.tf" {
					entries = append(entries, obj{"path": p, "type": "blob", "sha": strings.ReplaceAll(p, "/", "_")})
				}
			}
			return asJSON(obj{"sha": head, "tree": entries})
		case strings.HasPrefix(rest, "git/blobs/"):
			for p, content := range files {
				if strings.TrimPrefix(rest, "git/blobs/") == strings.ReplaceAll(p, "/", "_") {
					return answer(200, content)
				}
			}
		case rest == "compare/applied...restored":
			return asJSON(obj{"files": []obj{}})
		case strings.HasPrefix(rest, "compare/"):
			return asJSON(obj{"files": []obj{{"filename": "vpc/main.tf"}}})
		}
		t.Errorf("unexpected GitHub call: %s", r.URL.Path)
		return answer(404, "{}")
	})

	for name, c := range map[string]struct {
		head, status string
		want         bool
	}{
		"back, its destroy waits for a yes": {"restored", db.ItemAwaitingYes, true},
		"back, its destroy is running":      {"restored", db.ItemApplying, true},
		"back, its destroy was discarded":   {"restored", db.ItemDiscarded, false},
		"still gone":                        {"deleted", db.ItemAwaitingYes, false},
	} {
		t.Run(name, func(t *testing.T) {
			head = c.head
			repo, err := repos.CreateRepository(&models.Repository{Name: "r-" + uuid.NewString()[:8], FullName: "zz-test/back-" + uuid.NewString()[:8], URL: "https://github.invalid/r",
				Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: user})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				for _, q := range []string{`DELETE FROM rollouts WHERE repository_id = $1`, `DELETE FROM operations WHERE repository_id = $1`, `DELETE FROM repositories WHERE id = $1`} {
					if _, err := database.Exec(q, repo.ID); err != nil {
						t.Error(err)
					}
				}
			}()
			applied := &db.Operation{RepositoryID: repo.ID, UserID: user, Type: "apply", Status: "running", Application: "vpc", Environment: "vpc", CommitSHA: "applied"}
			if err := ops.Create(applied); err != nil {
				t.Fatal(err)
			}
			ops.UpdateSourceCommit(applied.ID, repo.FullName, "applied")
			if err := ops.Complete(applied.ID, "success", "", ""); err != nil {
				t.Fatal(err)
			}
			first := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "applied", Items: []*db.RolloutItem{
				{Application: "vpc", Status: db.ItemApplied, SourceSHA: "applied"},
				{Application: "web", Position: 1, Status: db.ItemApplied, SourceSHA: "applied", DependsOn: []string{"vpc"}}}}
			if err := store.Create(first); err != nil {
				t.Fatal(err)
			}
			store.SetStatus(first.ID, "done")
			if err := store.Create(&db.Rollout{RepositoryID: repo.ID, CommitSHA: "deleted", Items: []*db.RolloutItem{
				{Application: "vpc", Status: c.status, SourceSHA: "applied", Prune: true},
				{Application: "web", Position: 1, SourceSHA: "deleted", DependsOn: []string{"vpc"}}}}); err != nil {
				t.Fatal(err)
			}

			gh := NewGitHubAccess(nil, users)
			oh := NewOperationHandler(ops, repos, users, integrations, gh)
			oh.projects = projects
			h := NewWebhookHandler(repos, users, integrations, oh, NewRolloutEngine(oh, store, repos), nil, gh, NewSnapshotStore(), projects)
			ev, err := h.evaluate(repo, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(ev.inputs) != 2 {
				t.Fatalf("Applications: %+v", ev.inputs)
			}
			if got := ev.somethingNew(); got != c.want {
				t.Errorf("a new rollout = %v, want %v (%v)", got, c.want, ev.reasons)
			}
			if c.want && (ev.reasons["vpc"] == "" || ev.reasons["web"] == "" || len(ev.prunes) != 0) {
				t.Errorf("vpc and what depends on it should be planned as usual: %v %v", ev.reasons, ev.prunes)
			}
		})
	}
}
