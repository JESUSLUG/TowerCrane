package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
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
	c := db.RolloutCommit{SHA: "abc", Applications: []string{"vpc@test", "web@test", "same@test"}}
	r := &db.Rollout{RepositoryID: "proj", Items: []*db.RolloutItem{
		{Application: "vpc@test", Status: db.ItemApplied, PlanOpID: "p1", ApplyOpID: "a1"},
		{Application: "web@test", Status: db.ItemAwaitingYes, PlanOpID: "p2", Message: "secret reason"},
		{Application: "same@test", Status: db.ItemUnchanged},
		{Application: "broken@test", Status: db.ItemFailed, PlanOpID: "p3"}, // before this merge
	}}
	got := prComment("platform", c, r, "https://tc.example/")
	for _, want := range []string{"commit abc", "waits for approval", "| `vpc@test` | ✅ Applied | [Plan](https://tc.example/projects/proj/operations/p1) · [Apply](https://tc.example/projects/proj/operations/a1) |",
		"| `web@test` | ⏳ Waiting for approval | [Plan](https://tc.example/projects/proj/operations/p2) |"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "same@test") || strings.Contains(got, "broken@test") || strings.Contains(got, "secret reason") || strings.Contains(got, "destroy") {
		t.Errorf("must leave out what the merge doesn't affect, and reasons:\n%s", got)
	}

	r.Items[1].Prune = true
	if got := prComment("platform", c, r, ""); !strings.Contains(got, "A plan that **destroys** resources waits") || !strings.Contains(got, "| `web@test` | ⚠️ Waiting for approval to **destroy** it |") {
		t.Errorf("must say that it is a destroy:\n%s", got)
	}

	r.Items = []*db.RolloutItem{{Application: "vpc@test", Status: db.ItemRejected, PlanOpID: "p1"}}
	if got := prComment("platform", c, r, ""); !strings.Contains(got, "Not everything this merge affects was applied") || strings.Contains(got, "](") {
		t.Errorf("rejected, without FRONTEND_URL:\n%s", got)
	}

	r.Items = []*db.RolloutItem{{Application: "vpc@test", Status: db.ItemApplied}, {Application: "web@test", Status: db.ItemNoChanges}, {Application: "broken@test", Status: db.ItemFailed}}
	if got := prComment("platform", c, r, ""); !strings.Contains(got, "✅ Finished: everything this merge affects") || !strings.Contains(got, "| `web@test` | ✅ No changes |") {
		t.Errorf("everything it affects ended well:\n%s", got)
	}
}

// A pull request is told once its Applications can't move, whatever the rest
// of the rollout does.
func TestNewsFor(t *testing.T) {
	c := db.RolloutCommit{Applications: []string{"vpc", "web", "app"}}
	for name, x := range map[string]struct {
		vpc, web, app string
		paused        bool
		status, want  string
	}{
		"planning":                          {db.ItemPlanning, db.ItemWaiting, db.ItemWaiting, false, "running", ""},
		"waits, and so do its dependents":   {db.ItemAwaitingYes, db.ItemWaiting, db.ItemWaiting, false, "running", "vpc"},
		"applied, the next one starts":      {db.ItemApplied, db.ItemWaiting, db.ItemWaiting, false, "running", ""},
		"applied, the next one is paused":   {db.ItemApplied, db.ItemWaiting, db.ItemWaiting, true, "running", ""},
		"failed, the next one is skipped":   {db.ItemFailed, db.ItemWaiting, db.ItemWaiting, false, "running", ""},
		"failed, all skipped":               {db.ItemFailed, db.ItemSkipped, db.ItemSkipped, false, "running", "vpc web app"},
		"applied, the next one waits":       {db.ItemApplied, db.ItemAwaitingYes, db.ItemWaiting, false, "running", "web"},
		"applying":                          {db.ItemApplied, db.ItemApplying, db.ItemWaiting, false, "running", ""},
		"all ended":                         {db.ItemApplied, db.ItemNoChanges, db.ItemUnchanged, false, "running", "vpc web"},
		"superseded after it ended":         {db.ItemApplied, db.ItemNoChanges, db.ItemUnchanged, false, "superseded", "vpc web"},
		"superseded, the newer one goes on": {db.ItemApplied, db.ItemFailed, db.ItemSkipped, false, "superseded", ""},
	} {
		r := &db.Rollout{Status: x.status, Items: []*db.RolloutItem{
			{Application: "slow", Status: db.ItemPlanning}, // nothing to do with the merge
			{Application: "vpc", Status: x.vpc},
			{Application: "web", Status: x.web, DependsOn: []string{"vpc"}, Paused: x.paused},
			{Application: "app", Status: x.app, DependsOn: []string{"web"}}}}
		var got []string
		for _, it := range newsFor(r, c, nil) {
			got = append(got, it.Application)
		}
		if strings.Join(got, " ") != x.want {
			t.Errorf("%s: %q, want %q", name, got, x.want)
		}
	}
}

func TestWithOlderCommits(t *testing.T) {
	c := func(sha string, apps ...string) db.RolloutCommit {
		return db.RolloutCommit{RepositoryID: "r", SHA: sha, Applications: apps}
	}
	for name, x := range map[string]struct{ commits, older, want []db.RolloutCommit }{
		"the newer one takes its Applications": {[]db.RolloutCommit{c("b", "web")}, []db.RolloutCommit{c("a", "vpc", "web")}, []db.RolloutCommit{c("b", "web"), c("a", "vpc")}},
		"nothing left of the older":            {[]db.RolloutCommit{c("b", "web")}, []db.RolloutCommit{c("a", "web")}, []db.RolloutCommit{c("b", "web")}},
		"the same commit goes once":            {[]db.RolloutCommit{c("a", "web")}, []db.RolloutCommit{c("a", "vpc", "web")}, []db.RolloutCommit{c("a", "web", "vpc")}},
		"only older ones":                      {nil, []db.RolloutCommit{c("a", "vpc")}, []db.RolloutCommit{c("a", "vpc")}},
	} {
		if got := withOlderCommits(x.commits, x.older); !reflect.DeepEqual(got, x.want) {
			t.Errorf("%s: %+v, want %+v", name, got, x.want)
		}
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
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("since") != "2026-01-02T00:00:00Z" {
				t.Errorf("comments since %q", r.URL.Query().Get("since"))
			}
			comments := []map[string]string{}
			for _, p := range posted {
				_, body, _ := strings.Cut(p, " ")
				comments = append(comments, map[string]string{"body": body})
			}
			json.NewEncoder(w).Encode(comments)
			return
		}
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

	if err := commentOnMergedPR(context.Background(), gh, repo, "sha", "hi", "<!-- 1 -->"); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0] != "/repos/acme/infra/issues/3/comments hi\n<!-- 1 -->" {
		t.Fatalf("posted = %q", posted)
	}
	// GitHub posted it but the answer was lost: trying again finds it.
	if err := commentOnMergedPR(context.Background(), gh, repo, "sha", "hi", "<!-- 1 -->"); err != nil || len(posted) != 1 {
		t.Fatalf("posted twice: %v %q", err, posted)
	}
	if err := commentOnMergedPR(context.Background(), gh, repo, "direct", "hi", "<!-- 2 -->"); err != nil || len(posted) != 1 {
		t.Fatalf("a direct push has no pull request: %v %v", err, posted)
	}
	status = http.StatusForbidden
	if err := commentOnMergedPR(context.Background(), gh, repo, "sha", "hi", "<!-- 2 -->"); err == nil || !strings.Contains(err.Error(), "Read and write") {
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
			case strings.HasSuffix(r.URL.Path, "/comments") && r.Method == http.MethodGet:
				body = `[]`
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
		err = NewPRCommenter(nil, nil, NewGitHubAccess(app, nil)).comment(context.Background(), repo, "sha", "hi", "<!-- 1 -->")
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

	var said []string // "commit: news", or "commit: failed" when GitHub fails
	github := error(nil)
	e := &RolloutEngine{store: rollouts, comment: func(_ *db.Rollout, c db.RolloutCommit, news []*db.RolloutItem) error {
		text := c.SHA + ":"
		for _, it := range news {
			text += " " + it.Application + " " + it.Status
		}
		if github != nil {
			text = c.SHA + ": failed"
		}
		said = append(said, text)
		return github
	}}
	start := func(commits ...db.RolloutCommit) *db.Rollout {
		t.Helper()
		r := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "abc", Commits: commits, Items: []*db.RolloutItem{
			{Application: "vpc"}, {Application: "web", Position: 1}, {Application: "broken", Position: 2}, {Application: "same", Position: 3, Status: db.ItemUnchanged}}}
		if err := rollouts.Create(r); err != nil {
			t.Fatal(err)
		}
		r.Items[1].Paused = true // web doesn't move by itself
		if err := rollouts.UpdateItem(r.Items[1]); err != nil {
			t.Fatal(err)
		}
		return r
	}
	set := func(it *db.RolloutItem, status string) {
		t.Helper()
		it.Status = status
		it.PlanOpID = uuid.NewString()
		if err := rollouts.UpdateItem(it); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(when string, want ...string) {
		t.Helper()
		if !slices.Equal(said, want) {
			t.Fatalf("%s: said %q, want %q", when, said, want)
		}
		said = nil
	}
	commit := func(sha string, apps ...string) db.RolloutCommit {
		return db.RolloutCommit{RepositoryID: repo.ID, SHA: sha, Applications: apps}
	}

	r := start(commit("a", "vpc", "web", "same"))
	set(r.Items[2], db.ItemFailed)
	set(r.Items[0], db.ItemPlanning)
	e.tell(r.ID, false)
	expect("planning, and another one it doesn't affect failed")
	set(r.Items[0], db.ItemAwaitingYes)
	e.tell(r.ID, false)
	expect("waiting for a yes", "a: vpc awaiting_yes")
	set(r.Items[0], db.ItemAwaitingYes) // planned again
	e.tell(r.ID, false)
	expect("the same wait again")
	set(r.Items[0], db.ItemApplied)
	set(r.Items[1], db.ItemBlocked)
	e.tell(r.ID, false)
	expect("the next Application is blocked", "a: vpc applied web blocked")
	set(r.Items[1], db.ItemApplied)
	rollouts.SetStatus(r.ID, "done")
	e.tell(r.ID, false)
	expect("everything it affects ended", "a: web applied")
	e.retryComments()
	expect("the end, again")

	// GitHub fails for one commit: only that one is tried again.
	r = start(commit("b", "vpc"), commit("c", "web"))
	set(r.Items[0], db.ItemFailed)
	github = errors.New("github down")
	e.tell(r.ID, false)
	expect("GitHub fails", "b: failed")
	set(r.Items[1], db.ItemSkipped)
	github = nil
	rollouts.SetStatus(r.ID, "done")
	e.retryComments()
	expect("too soon to try b again", "c: web skipped")
	for _, again := range e.retellAt {
		again.at = time.Now()
	}
	e.retryComments()
	expect("GitHub is back", "b: vpc failed")
	e.retryComments()
	expect("nothing left")
	(&RolloutEngine{store: rollouts, comment: e.comment}).retryComments()
	expect("nor after a restart")

	// A restart before it could be posted.
	r = start(commit("d", "vpc"))
	set(r.Items[0], db.ItemFailed)
	(&RolloutEngine{store: rollouts, comment: e.comment}).retryComments()
	expect("after a restart", "d: vpc failed")

	// A newer rollout goes on with a commit that was already told.
	old := start(commit("e", "vpc", "web"))
	set(old.Items[0], db.ItemAwaitingYes)
	e.tell(old.ID, false)
	expect("before the newer one", "e: vpc awaiting_yes")
	r = start(commit("f", "broken"), commit("e", "vpc", "web"))
	set(old.Items[1], db.ItemFailed)
	e.tell(old.ID, false)
	expect("superseded")
	set(r.Items[0], db.ItemAwaitingYes)
	set(r.Items[1], db.ItemAwaitingYes)
	e.tell(r.ID, false)
	expect("the newer one", "e: web awaiting_yes")

	// All of a merge ended well, and another one came before saying it.
	old = start(commit("g", "vpc"), commit("h", "vpc", "web"))
	set(old.Items[0], db.ItemNoChanges)
	set(old.Items[1], db.ItemPlanning)
	r = start()
	e.tell(old.ID, false)
	expect("superseded, but g ended", "g: vpc no_changes")

	manual := start()
	set(manual.Items[0], db.ItemAwaitingYes)
	e.tell(manual.ID, false)
	expect("a forced Refresh has no commit")
}
