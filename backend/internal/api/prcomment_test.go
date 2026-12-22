package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/githubapp"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/go-github/v56/github"
	"github.com/google/uuid"
)

func TestPRComment(t *testing.T) {
	r := &db.Rollout{RepositoryID: "proj", Items: []*db.RolloutItem{
		{Application: "vpc@test", Status: db.ItemApplied, PlanOpID: "p1", ApplyOpID: "a1"},
		{Application: "web@test", Status: db.ItemAwaitingYes, PlanOpID: "p2", Message: "secret reason"},
		{Application: "other@test", Status: db.ItemUnchanged},
	}}
	got := prComment("platform", "abc", r, "https://tc.example/")
	for _, want := range []string{"waits for approval", "| `vpc@test` | ✅ Applied | [Plan](https://tc.example/projects/proj/operations/p1) · [Apply](https://tc.example/projects/proj/operations/a1) |",
		"| `web@test` | ⏳ Waiting for approval | [Plan](https://tc.example/projects/proj/operations/p2) |"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "other@test") || strings.Contains(got, "secret reason") {
		t.Errorf("must leave out unaffected Applications and reasons:\n%s", got)
	}

	r.Items = []*db.RolloutItem{{Application: "vpc@test", Status: db.ItemRejected, PlanOpID: "p1"}}
	if got := prComment("platform", "abc", r, ""); !strings.Contains(got, "not everything was applied") || strings.Contains(got, "](") {
		t.Errorf("rejected, without FRONTEND_URL:\n%s", got)
	}
}

func TestCommentOnMergedPR(t *testing.T) {
	var posted []string
	status := http.StatusCreated
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/infra/commits/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/direct/") {
			fmt.Fprint(w, `[]`)
			return
		}
		// #1 is open and #2 merged as another commit: only #3 produced this one.
		fmt.Fprint(w, `[{"number":1,"merge_commit_sha":"sha"},
			{"number":2,"merge_commit_sha":"old","merged_at":"2026-01-01T00:00:00Z"},
			{"number":3,"merge_commit_sha":"sha","merged_at":"2026-01-02T00:00:00Z"}]`)
	})
	mux.HandleFunc("/repos/acme/infra/issues/", func(w http.ResponseWriter, r *http.Request) {
		var c struct{ Body string }
		json.NewDecoder(r.Body).Decode(&c)
		posted = append(posted, r.URL.Path+" "+c.Body)
		w.WriteHeader(status)
		fmt.Fprint(w, `{}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	gh := github.NewClient(nil)
	gh.BaseURL, _ = url.Parse(srv.URL + "/")
	repo := &models.Repository{Owner: "acme", Name: "infra"}

	if err := commentOnMergedPR(context.Background(), gh, repo, "sha", "hi"); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0] != "/repos/acme/infra/issues/3/comments hi" {
		t.Fatalf("posted = %v", posted)
	}
	if err := commentOnMergedPR(context.Background(), gh, repo, "direct", "hi"); err != nil || len(posted) != 1 {
		t.Fatalf("a direct push has no pull request: %v %v", err, posted)
	}
	status = http.StatusForbidden
	if err := commentOnMergedPR(context.Background(), gh, repo, "sha", "hi"); err == nil || !strings.Contains(err.Error(), "Read and write") {
		t.Fatalf("without the permission: %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The permission was accepted after the cached token was created: the
// comment gets through with a new token. Without it, one retry and no more.
func TestCommentWithNewToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_ID", "1")
	t.Setenv("GITHUB_APP_SLUG", "tc")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	repo := &models.Repository{Owner: "acme", Name: "infra", InstallationID: 7}

	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	for _, accepted := range []bool{true, false} {
		tokens, attempts, posted := 0, 0, 0
		http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
			status, body := http.StatusOK, `[{"number":3,"merge_commit_sha":"sha","merged_at":"2026-01-02T00:00:00Z"}]`
			switch {
			case strings.HasSuffix(r.URL.Path, "/access_tokens"):
				tokens++
				status, body = http.StatusCreated, fmt.Sprintf(`{"token":"t%d","expires_at":%q}`, tokens, time.Now().Add(time.Hour).Format(time.RFC3339))
			case strings.HasSuffix(r.URL.Path, "/comments"):
				attempts++
				status, body = http.StatusForbidden, `{"message":"Resource not accessible by integration"}`
				if accepted && r.Header.Get("Authorization") == "Bearer t2" {
					posted++
					status, body = http.StatusCreated, `{}`
				}
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})
		app, err := githubapp.FromEnv()
		if err != nil {
			t.Fatal(err)
		}
		err = NewPRCommenter(nil, nil, NewGitHubAccess(app, nil)).comment(context.Background(), repo, "sha", "hi")
		if (err == nil) != accepted || attempts != 2 || tokens != 2 || (posted == 1) != accepted {
			t.Fatalf("accepted=%v: err=%v attempts=%d tokens=%d posted=%d", accepted, err, attempts, tokens, posted)
		}
	}
}

// What is commented, and when. Needs a Postgres: TOWERCRANE_TEST_DB=1.
func TestRolloutNews(t *testing.T) {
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
	repos, rollouts := db.NewRepositoryStore(database), db.NewRolloutStore(database)
	for _, s := range []interface{ CreateTables() error }{db.NewUserStore(database), repos, rollouts} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, name, created_at, updated_at) VALUES ($1, $2, 'news-test', $3, $3)`,
		user, user+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM users WHERE id = $1`, user)
	repo, err := repos.CreateRepository(&models.Repository{Name: "infra", FullName: "zz-test/news-" + uuid.NewString()[:8],
		URL: "https://github.com/zz-test/infra", Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: user})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM repositories WHERE id = $1`, repo.ID)

	said := 0
	e := &RolloutEngine{store: rollouts, announce: func(*db.Rollout) { said++ }}
	start := func(commits []db.RolloutCommit) *db.Rollout {
		t.Helper()
		r := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "abc", Commits: commits, Items: []*db.RolloutItem{
			{Application: "vpc"}, {Application: "web", Position: 1}, {Application: "same", Position: 2, Status: db.ItemUnchanged}}}
		if err := rollouts.Create(r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	set := func(it *db.RolloutItem, status string) {
		t.Helper()
		it.Status = status
		if it.PlanOpID == "" {
			it.PlanOpID = uuid.NewString()
		}
		if err := rollouts.UpdateItem(it); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(r *db.Rollout, want bool, when string) {
		t.Helper()
		if got := e.takeNews(r.ID); (got != nil) != want {
			t.Fatalf("%s: news = %v, want %v", when, got != nil, want)
		}
	}
	commits := []db.RolloutCommit{{RepositoryID: repo.ID, SHA: "abc"}}

	r := start(commits)
	set(r.Items[0], db.ItemPlanning)
	expect(r, false, "planning")
	set(r.Items[0], db.ItemAwaitingYes)
	expect(r, true, "waiting for a yes")
	expect(r, false, "the same wait again")
	set(r.Items[0], db.ItemApplied)
	set(r.Items[1], db.ItemAwaitingYes)
	expect(r, true, "the next Application waits")
	set(r.Items[1], db.ItemApplied)
	expect(r, false, "not marked as done yet")
	rollouts.SetStatus(r.ID, "done")
	expect(r, true, "done")
	expect(r, false, "done, again")

	old := start(commits)
	set(old.Items[0], db.ItemAwaitingYes)
	start(nil) // a newer commit
	expect(old, false, "superseded")

	manual := start(nil)
	set(manual.Items[0], db.ItemAwaitingYes)
	expect(manual, false, "a forced Refresh has no commit")
}
