package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// From a merge to its comment: only what it affects, also when broken (which
// it doesn't touch) is planned with it, and when it replaces a rollout that
// was still running. Every plan fails: GitHub doesn't give its code.
// Needs a Postgres: TOWERCRANE_TEST_DB=1.
func TestCommentWhatTheMergeAffects(t *testing.T) {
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
	repo, err := repos.CreateRepository(&models.Repository{Name: "r-" + uuid.NewString()[:8], FullName: "zz-test/merge-" + uuid.NewString()[:8], URL: "https://github.invalid/r",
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

	if err := projects.Create(repo.ID, "merge", manifest.DefaultLayout()); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{}
	dir := strings.TrimSuffix(manifest.DefaultLayout().Dir, "/")
	for name, spec := range map[string]string{"vpc": "", "web": "  syncPolicy:\n    dependsOn: [vpc]\n", "dns": "", "broken": ""} {
		files[dir+"/"+name+".yaml"] = "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: " + name + "\nspec:\n  source:\n    path: " + name + "\n" + spec
		files[name+"/main.tf"] = "# " + name + "\n"
	}
	// What each commit changed. c1 is where everything but broken was applied.
	history := []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9"}
	changed := map[string]string{"c2": "vpc/main.tf", "c3": "broken/main.tf", "c4": "dns/main.tf", "c5": "broken/main.tf",
		"c6": "vpc/main.tf", "c7": "web/main.tf", "c8": "dns/main.tf", "c9": dir + "/new.yaml"}
	head := "c1"
	real := http.DefaultTransport
	defer func() { http.DefaultTransport = real }()
	http.DefaultTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		type obj = map[string]any
		status, body := http.StatusOK, any(nil)
		_, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/repos/zz-test/"), "/")
		switch {
		case strings.HasPrefix(rest, "branches/"):
			body = obj{"name": "main", "commit": obj{"sha": head}}
		case strings.HasPrefix(rest, "git/trees/"):
			entries := []obj{}
			for p := range files {
				entries = append(entries, obj{"path": p, "type": "blob", "sha": strings.ReplaceAll(p, "/", "_")})
			}
			body = obj{"sha": head, "tree": entries}
		case strings.HasPrefix(rest, "git/blobs/"):
			for p, content := range files {
				if strings.TrimPrefix(rest, "git/blobs/") == strings.ReplaceAll(p, "/", "_") {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(content)), Request: r}, nil
				}
			}
		case strings.HasPrefix(rest, "compare/"):
			base, to, _ := strings.Cut(strings.TrimPrefix(rest, "compare/"), "...")
			list := []obj{}
			for _, c := range history[slices.Index(history, base)+1 : slices.Index(history, to)+1] {
				list = append(list, obj{"filename": changed[c]})
			}
			body = obj{"files": list}
		default:
			status = http.StatusNotFound
		}
		b, _ := json.Marshal(body)
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
	})

	first := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "c1"}
	for i, name := range []string{"broken", "dns", "vpc", "web"} {
		it := &db.RolloutItem{Application: name, Position: i, Status: db.ItemApplied, SourceSHA: "c1"}
		if name == "broken" {
			it.Status = db.ItemFailed
		}
		first.Items = append(first.Items, it)
	}
	if err := store.Create(first); err != nil {
		t.Fatal(err)
	}
	store.SetStatus(first.ID, "done")
	if _, err := repos.InitLastSeen(repo.ID, "c1"); err != nil {
		t.Fatal(err)
	}

	gh := NewGitHubAccess(nil, users)
	oh := NewOperationHandler(ops, repos, users, integrations, gh)
	oh.projects = projects
	engine := NewRolloutEngine(oh, store, repos)
	said := make(chan string, 20)
	engine.comment = func(_ *db.Rollout, c db.RolloutCommit, news []*db.RolloutItem) error {
		text := c.SHA + ":"
		for _, it := range news {
			text += " " + it.Application + " " + it.Status
		}
		said <- text
		return nil
	}
	h := NewWebhookHandler(repos, users, integrations, oh, engine, nil, gh, NewSnapshotStore(), projects)

	// ends waits for the latest rollout to end and for its comments.
	ends := func(when string, want ...string) {
		t.Helper()
		var got []string
		for range want {
			select {
			case s := <-said:
				got = append(got, s)
			case <-time.After(20 * time.Second):
				t.Fatalf("%s: only said %q, want %q", when, got, want)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: said %q, want %q", when, got, want)
		}
		latest, err := store.ListByRepository(repo.ID, 1)
		if err != nil || latest[0].Status != "done" {
			t.Fatalf("%s: %+v %v", when, latest, err)
		}
		engine.tell(latest[0].ID, false) // after the one that is still recording
		if len(said) > 0 {
			t.Fatalf("%s: also said %q", when, <-said)
		}
	}
	status := func(app string) string {
		t.Helper()
		latest, err := store.ListByRepository(repo.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range latest[0].Items {
			if it.Application == app {
				return it.Status
			}
		}
		return ""
	}

	head = "c2"
	h.onDefaultBranchCommit(repo, "c2")
	ends("a merge that changes vpc", "c2: vpc failed web skipped")
	if got := status("broken"); got != db.ItemFailed {
		t.Fatalf("broken is planned with it, and fails again: %s", got)
	}

	head = "c3"
	if res, err := h.RefreshApps(context.Background(), repo, appSelection{Apps: []string{"broken"}}); err != nil || !res.Processing {
		t.Fatalf("Refresh of broken: %+v %v", res, err)
	}
	ends("Refresh of what c3 changed", "c3: broken failed")

	// The rollout of c3 is still running, and nobody was told about web.
	running := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "c3", Commits: []db.RolloutCommit{{RepositoryID: repo.ID, SHA: "x", Applications: []string{"vpc", "web"}}},
		Items: []*db.RolloutItem{{Application: "broken", Status: db.ItemFailed, SourceSHA: "c3"}, {Application: "dns", Status: db.ItemUnchanged, SourceSHA: "c1"},
			{Application: "vpc", Status: db.ItemPlanning, SourceSHA: "c3"}, {Application: "web", SourceSHA: "c3", DependsOn: []string{"vpc"}}}}
	if err := store.Create(running); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repos.ClaimCommit(repo.ID, "c3"); err != nil {
		t.Fatal(err)
	}
	// The first two plans (broken and dns) fail right away; the third (vpc)
	// hangs until dns, which has nothing to do with it, was told, and told
	// again after its apply.
	bin := t.TempDir()
	if err := os.WriteFile(bin+"/git", []byte("#!/bin/sh\necho >> "+bin+"/calls\nif [ $(wc -l < "+bin+"/calls) -gt 2 ]; then until [ -e "+bin+"/go ]; do sleep 0.05; done; fi\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	head = "c4"
	h.onDefaultBranchCommit(repo, "c4")
	select {
	case s := <-said:
		if got := status("vpc"); s != "c4: dns failed" || got != db.ItemPlanning {
			t.Errorf("said %q with vpc %s", s, got)
		}
	case <-time.After(10 * time.Second):
		t.Error("dns waits for vpc to be told")
	}
	latest, err := store.ListByRepository(repo.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range latest[0].Items {
		if it.Application == "dns" {
			// As if its plan had waited for a "yes" instead of failing.
			c4 := db.RolloutCommit{RepositoryID: repo.ID, SHA: "c4"}
			for i := 0; ; i++ { // the comment above is being recorded
				if told, err := store.Told(repo.ID, c4); err != nil || i == 100 {
					t.Fatal(told, err)
				} else if told["dns"] != "" {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			it.Status = db.ItemAwaitingYes
			if err := store.UpdateItem(it); err != nil {
				t.Fatal(err)
			}
			if err := store.SetTold(repo.ID, c4, []*db.RolloutItem{it}); err != nil {
				t.Fatal(err)
			}
			engine.onPlanResolved(it.PlanOpID, &db.Operation{ID: uuid.NewString(), Status: "success"})
		}
	}
	select {
	case s := <-said:
		if got := status("vpc"); s != "c4: dns applied" || got != db.ItemPlanning {
			t.Errorf("after the apply: said %q with vpc %s", s, got)
		}
	case <-time.After(10 * time.Second):
		t.Error("the apply of dns waits for vpc to be told")
	}
	if err := os.WriteFile(bin+"/go", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ends("a merge that replaces a running rollout", "x: vpc failed web skipped")

	// That rollout ended, and vpc and web are still pending: they are planned
	// again with a merge that has nothing to do with them, and x is told.
	x := db.RolloutCommit{RepositoryID: repo.ID, SHA: "x"}
	if err := store.SetTold(repo.ID, x, []*db.RolloutItem{{Application: "vpc", Status: db.ItemAwaitingYes}, {Application: "web", Status: db.ItemAwaitingYes}}); err != nil {
		t.Fatal(err)
	}
	head = "c5"
	h.onDefaultBranchCommit(repo, "c5")
	ends("a merge after a rollout that didn't end well", "c5: broken failed", "x: vpc failed web skipped")

	// Only what a person chose, among the changes of vpc, web and dns.
	refresh := func(sel appSelection, processing, needsProject bool, says string) {
		t.Helper()
		res, err := h.RefreshApps(context.Background(), repo, sel)
		if err != nil || res.Processing != processing || res.NeedsProject != needsProject || !strings.HasPrefix(res.Message, says) {
			t.Fatalf("Refresh of %v %q: %+v %v, want %q", sel.Apps, sel.Groups, res, err, says)
		}
	}
	plannedAt := func(app string) string {
		t.Helper()
		latest, err := store.ListByRepository(repo.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range latest[0].Items {
			if it.Application == app {
				return it.SourceSHA
			}
		}
		return ""
	}
	head = "c8"
	refresh(appSelection{Apps: []string{"web"}}, false, true, "web has changes, but it depends on others")
	refresh(appSelection{Apps: []string{"web", "vpc"}}, true, false, "New changes in web, vpc: planning them")
	ends("Refresh of two of the three", "c8: vpc failed web skipped")
	if got := plannedAt("dns"); got != "c5" {
		t.Fatalf("dns wasn't chosen, but it was planned at %s", got)
	}
	noGroup := []string{""}
	refresh(appSelection{Groups: noGroup, Can: func(app string) bool { return app != "dns" }}, false, false, "Already up to date")
	refresh(appSelection{Groups: []string{"other"}}, false, false, "No Applications to refresh")
	refresh(appSelection{Groups: noGroup}, true, false, "New changes in dns: planning it")
	ends("Refresh of the ones without group", "c8: dns failed")

	// Only the manifests: nothing is planned, and the poll still handles c9.
	files[dir+"/new.yaml"] = strings.ReplaceAll(files[dir+"/dns.yaml"], "dns", "new")
	files["new/main.tf"] = "# new\n"
	head = "c9"
	for _, says := range []string{"Manifests updated", "Manifests already up to date"} {
		if res, err := h.RefreshManifests(context.Background(), repo); err != nil || res.Processing || !strings.HasPrefix(res.Message, says) {
			t.Fatalf("Refresh of the manifests: %+v %v, want %q", res, err, says)
		}
	}
	refresh(appSelection{Apps: []string{"new"}}, false, true, "new has changes that need a new rollout")
	if _, err := h.RefreshApps(context.Background(), repo, appSelection{Apps: []string{"gone"}}); err == nil {
		t.Fatal("Refresh of an Application that isn't there")
	}
	if isNew, _, err := repos.ClaimCommit(repo.ID, "c9"); err != nil || !isNew {
		t.Fatalf("a partial Refresh took c9 from the poll: %v", err)
	}
}
