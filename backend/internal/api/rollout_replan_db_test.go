package api

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/uuid"
)

// "Plan again" on an Application whose rollout waits for a "yes": the rollout
// goes on with the new plan. Needs a Postgres: TOWERCRANE_TEST_DB=1.
func TestRolloutFollowsNewPlan(t *testing.T) {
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
	ops, store := db.NewOperationStore(database), db.NewRolloutStore(database)
	for _, s := range []interface{ CreateTables() error }{users, repos, ops, integrations, store} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, created_at, updated_at) VALUES ($1, $2, $3, $3)`, user, user+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM users WHERE id = $1`, user)

	// scenario is a rollout where vpc waits for a "yes" to plan and web
	// depends on vpc.
	type scenario struct {
		t       *testing.T
		oh      *OperationHandler
		repo    *models.Repository
		rollout string
		plan    *db.Operation
		said    chan string // comments on the pull request
	}
	newPlanOf := func(s *scenario, prune bool) *db.Operation {
		s.t.Helper()
		op := &db.Operation{RepositoryID: s.repo.ID, UserID: user, Type: "plan", Status: "running", Application: "vpc", Environment: "vpc", Prune: prune}
		if err := ops.Create(op); err != nil {
			s.t.Fatal(err)
		}
		return op
	}
	newPlan := func(s *scenario) *db.Operation { s.t.Helper(); return newPlanOf(s, false) }
	// finish ends a plan as afterPlan does.
	finish := func(s *scenario, op *db.Operation, changes, waits bool, note string) {
		s.t.Helper()
		op.HasChanges, op.AwaitingConfirmation, op.PolicyNote = changes, waits, note
		if err := s.oh.setPlanResult(op); err != nil {
			s.t.Fatal(err)
		}
		s.oh.complete(op, "success", "", "")
	}
	start := func(t *testing.T, prune bool) *scenario {
		t.Helper()
		// Connected through a GitHub App that isn't configured: web's plan
		// starts and fails right away, without reaching GitHub.
		repo, err := repos.CreateRepository(&models.Repository{Name: "r", FullName: "zz-test/follow-" + uuid.NewString()[:8], URL: "https://github.invalid/r",
			Owner: "zz-test", DefaultBranch: "main", GitHubID: time.Now().UnixNano(), ConnectedBy: user, InstallationID: 7})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			for _, q := range []string{`DELETE FROM rollouts WHERE repository_id = $1`, `DELETE FROM operations WHERE repository_id = $1`, `DELETE FROM repositories WHERE id = $1`} {
				if _, err := database.Exec(q, repo.ID); err != nil {
					t.Error(err)
				}
			}
		})
		s := &scenario{t: t, repo: repo, oh: NewOperationHandler(ops, repos, users, integrations, NewGitHubAccess(nil, users))}
		s.said = make(chan string, 50)
		NewRolloutEngine(s.oh, store, repos).comment = func(_ *db.Rollout, _ db.RolloutCommit, news []*db.RolloutItem) error {
			for _, it := range news {
				s.said <- it.Application + " " + it.Status
			}
			return nil
		}
		s.plan = newPlanOf(s, prune)
		finish(s, s.plan, true, true, "Waiting for the first plan")
		r := &db.Rollout{RepositoryID: repo.ID, CommitSHA: "abc", Commits: []db.RolloutCommit{{RepositoryID: repo.ID, SHA: "abc", Applications: []string{"vpc"}}}, Items: []*db.RolloutItem{
			{Application: "vpc", Status: db.ItemAwaitingYes, Prune: prune},
			{Application: "web", Position: 1, DependsOn: []string{"vpc"}}}}
		if err := store.Create(r); err != nil {
			t.Fatal(err)
		}
		r.Items[0].PlanOpID = s.plan.ID
		if err := store.UpdateItem(r.Items[0]); err != nil {
			t.Fatal(err)
		}
		s.rollout = r.ID
		return s
	}
	get := func(s *scenario) (r *db.Rollout, vpc, web *db.RolloutItem) {
		s.t.Helper()
		r, err := store.Get(s.rollout)
		if err != nil {
			s.t.Fatal(err)
		}
		return r, r.Items[0], r.Items[1]
	}
	// ends waits for the rollout to end with vpc in a status, and says
	// whether web was started.
	ends := func(s *scenario, vpcStatus string, webStarted bool) {
		s.t.Helper()
		for i := 0; ; i++ {
			r, vpc, web := get(s)
			if r.Status == "done" && vpc.Status == vpcStatus && (web.PlanOpID != "") == webStarted {
				return
			}
			if i == 60 {
				s.t.Fatalf("rollout %s: vpc %s (%s), web %s (%s)", r.Status, vpc.Status, vpc.Message, web.Status, web.Message)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// apply says "yes" to a plan and applies it.
	apply := func(s *scenario, plan *db.Operation) {
		s.t.Helper()
		if ok, err := ops.ClaimConfirmation(plan.ID, "Confirmed"); err != nil || !ok {
			s.t.Fatalf("confirming: %v %v", ok, err)
		}
		op := &db.Operation{RepositoryID: s.repo.ID, UserID: user, Type: "apply", Status: "running", Application: "vpc", Environment: "vpc", SourcePlanID: plan.ID}
		if err := ops.Create(op); err != nil {
			s.t.Fatal(err)
		}
		s.oh.complete(op, "success", "", "")
		op.Status = "success"
		s.oh.planResolved(plan.ID, op)
	}

	t.Run("approved", func(t *testing.T) {
		s := start(t, false)
		b := newPlan(s)
		finish(s, b, true, true, "Waiting for the second plan")
		_, vpc, web := get(s)
		if vpc.PlanOpID != b.ID || vpc.Status != db.ItemAwaitingYes || vpc.Message != "Waiting for the second plan" || web.PlanOpID != "" {
			t.Fatalf("after planning again: %+v %+v", vpc, web)
		}
		apply(s, b)
		ends(s, db.ItemApplied, true)
	})
	t.Run("replaced twice", func(t *testing.T) {
		s := start(t, false)
		finish(s, newPlan(s), true, true, "Waiting")
		c := newPlan(s)
		finish(s, c, true, true, "Waiting")
		apply(s, c)
		ends(s, db.ItemApplied, true)
	})
	t.Run("discarded", func(t *testing.T) {
		s := start(t, false)
		b := newPlan(s)
		finish(s, b, true, true, "Waiting")
		if ok, err := ops.ClaimConfirmation(b.ID, "Discarded"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		s.oh.planResolved(b.ID, nil)
		ends(s, db.ItemDiscarded, false)
	})
	// The plan was discarded and the rollout ended; someone plans again.
	discarded := func(t *testing.T) *scenario {
		t.Helper()
		s := start(t, false)
		if ok, err := ops.ClaimConfirmation(s.plan.ID, "Discarded"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		s.oh.planResolved(s.plan.ID, nil)
		ends(s, db.ItemDiscarded, false)
		return s
	}
	hears := func(s *scenario, want string) {
		s.t.Helper()
		select {
		case got := <-s.said:
			if got != want {
				s.t.Fatalf("said %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			s.t.Fatalf("didn't say %q", want)
		}
	}
	t.Run("planned again after it was discarded", func(t *testing.T) {
		s := discarded(t)
		hears(s, "vpc discarded")
		b := newPlan(s)
		finish(s, b, true, true, "Waiting again")
		hears(s, "vpc awaiting_yes")
		if r, vpc, web := get(s); r.Status != "running" || vpc.PlanOpID != b.ID || web.Status != db.ItemWaiting {
			t.Fatalf("the rollout should go on: %s %+v %+v", r.Status, vpc, web)
		}
		apply(s, b)
		hears(s, "vpc applied")
		ends(s, db.ItemApplied, true)
	})
	t.Run("without changes after it was discarded", func(t *testing.T) {
		s := discarded(t)
		hears(s, "vpc discarded")
		finish(s, newPlan(s), false, false, "No changes")
		hears(s, "vpc no_changes")
		ends(s, db.ItemNoChanges, true)
	})
	t.Run("planned again after its apply failed", func(t *testing.T) {
		s := start(t, false)
		hears := func(want string) { t.Helper(); hears(s, want) }
		if ok, err := ops.ClaimConfirmation(s.plan.ID, "Confirmed"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		s.oh.planResolved(s.plan.ID, &db.Operation{ID: uuid.NewString(), Status: "failed", Error: "boom"})
		hears("vpc failed")
		b := newPlan(s)
		finish(s, b, true, true, "Waiting again")
		hears("vpc awaiting_yes")
		apply(s, b)
		hears("vpc applied")
		ends(s, db.ItemApplied, true)
	})
	t.Run("what a discarded one doesn't follow", func(t *testing.T) {
		s := discarded(t)
		finish(s, newPlan(s), true, false, "Apply blocked")
		finish(s, newPlanOf(s, true), true, true, "A destroy")
		emergency := newPlan(s)
		emergency.Emergency = true
		finish(s, emergency, true, true, "Emergency")
		if r, vpc, _ := get(s); r.Status != "done" || vpc.Status != db.ItemDiscarded || vpc.PlanOpID != s.plan.ID {
			t.Fatalf("it should stay discarded: %s %+v", r.Status, vpc)
		}
		if err := store.Create(&db.Rollout{RepositoryID: s.repo.ID, CommitSHA: "def", Items: []*db.RolloutItem{{Application: "vpc", Status: db.ItemApplied}}}); err != nil {
			t.Fatal(err)
		}
		finish(s, newPlan(s), true, true, "Waiting")
		if _, vpc, _ := get(s); vpc.Status != db.ItemDiscarded {
			t.Fatalf("only the latest rollout goes on: %+v", vpc)
		}
	})
	t.Run("no changes", func(t *testing.T) {
		s := start(t, false)
		finish(s, newPlan(s), false, false, "No changes")
		ends(s, db.ItemNoChanges, true)
		if a, err := ops.GetByID(s.plan.ID); err != nil || a.AwaitingConfirmation || !strings.HasPrefix(a.PolicyNote, "Superseded") {
			t.Fatalf("the old plan can still be approved: %+v %v", a, err)
		}
	})
	t.Run("blocked or failed", func(t *testing.T) {
		s := start(t, false)
		finish(s, newPlan(s), true, false, "Apply blocked")
		s.oh.fail(newPlan(s), "", "boom")
		if _, vpc, _ := get(s); vpc.PlanOpID != s.plan.ID || vpc.Status != db.ItemAwaitingYes {
			t.Fatalf("the first plan should keep waiting: %+v", vpc)
		}
		apply(s, s.plan)
		ends(s, db.ItemApplied, true)
	})
	t.Run("approved while planning again", func(t *testing.T) {
		s := start(t, false)
		b := newPlan(s)
		if ok, err := ops.ClaimConfirmation(s.plan.ID, "Confirmed"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		a := &db.Operation{RepositoryID: s.repo.ID, UserID: user, Type: "apply", Status: "pending", Application: "vpc", Environment: "vpc", SourcePlanID: s.plan.ID}
		if err := ops.Create(a); err != nil {
			t.Fatal(err)
		}
		s.oh.planResolved(s.plan.ID, a)
		finish(s, b, true, true, "Waiting")
		s.oh.retireOutdated(a) // the apply starts
		if got, err := ops.GetByID(b.ID); err != nil || got.AwaitingConfirmation || !strings.HasPrefix(got.PolicyNote, "Outdated") {
			t.Fatalf("a plan made before the apply can still be approved: %+v %v", got, err)
		}
		s.oh.complete(a, "success", "", "")
		a.Status = "success"
		s.oh.planResolved(s.plan.ID, a)
		ends(s, db.ItemApplied, true)
	})
	t.Run("emergency apply keeps the plan the rollout waits for", func(t *testing.T) {
		s := start(t, false)
		s.oh.retireOutdated(&db.Operation{ID: uuid.NewString(), RepositoryID: s.repo.ID, Application: "vpc"})
		if a, err := ops.GetByID(s.plan.ID); err != nil || !a.AwaitingConfirmation {
			t.Fatalf("the rollout waits for a plan nobody can approve: %+v %v", a, err)
		}
		finish(s, newPlan(s), false, false, "No changes")
		ends(s, db.ItemNoChanges, true)
	})
	// A plan of the other kind (a destroy or not) can't take the place of the
	// one the rollout waits for, so that one can still be approved.
	for name, c := range map[string]struct {
		prune, waits bool
		end          string
	}{
		"a destroy waits, a plan without changes": {true, false, db.ItemDestroyed},
		"a destroy waits, a plan that waits too":  {true, true, db.ItemDestroyed},
		"a plan waits, a destroy without changes": {false, false, db.ItemApplied},
		"a plan waits, a destroy that waits too":  {false, true, db.ItemApplied},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t, c.prune)
			finish(s, newPlanOf(s, !c.prune), c.waits, c.waits, "The other kind")
			if _, vpc, _ := get(s); vpc.PlanOpID != s.plan.ID || vpc.Status != db.ItemAwaitingYes {
				t.Fatalf("a plan of another kind replaced the one that waits: %+v", vpc)
			}
			if a, err := ops.GetByID(s.plan.ID); err != nil || !a.AwaitingConfirmation {
				t.Fatalf("the rollout waits for a plan nobody can approve: %+v %v", a, err)
			}
			apply(s, s.plan)
			ends(s, c.end, true)
		})
	}
	t.Run("a destroy no rollout follows any more", func(t *testing.T) {
		s := start(t, true)
		if err := store.Create(&db.Rollout{RepositoryID: s.repo.ID, CommitSHA: "def", Items: []*db.RolloutItem{{Application: "vpc", Status: db.ItemPlanning}}}); err != nil {
			t.Fatal(err)
		}
		finish(s, newPlan(s), false, false, "No changes")
		if a, err := ops.GetByID(s.plan.ID); err != nil || a.AwaitingConfirmation {
			t.Fatalf("the destroy of a replaced rollout can still be approved: %+v %v", a, err)
		}
	})
}
