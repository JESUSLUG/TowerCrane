package e2e

import (
	"log"
	"os"
	"strings"
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/e2e/harness"
)

const main = "lambda/main.tf"

var env *harness.Env

func TestMain(m *testing.M) {
	if os.Getenv("TOWERCRANE_E2E") == "" {
		log.Print("skipped: use backend/e2e/run.sh, which starts Postgres and Floci")
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "towercrane-e2e-")
	if err != nil {
		log.Fatal(err)
	}
	if env, err = harness.Start("127.0.0.1:0", dir, "", Scenarios); err != nil {
		log.Fatal(err)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// lambda fails when the function doesn't exist.
func lambda(t *testing.T, name string) *harness.Lambda {
	t.Helper()
	f := env.Lambda(t, name)
	if f == nil {
		t.Fatalf("%s doesn't exist in AWS", name)
	}
	return f
}

func gone(t *testing.T, name string) {
	t.Helper()
	if env.Lambda(t, name) != nil {
		t.Fatalf("%s exists in AWS", name)
	}
}

func greets(t *testing.T, name, want string) {
	t.Helper()
	if got := lambda(t, name).Environment.Variables["GREETING"]; got != want {
		t.Fatalf("%s says %q in AWS, want %q", name, got, want)
	}
}

func says(t *testing.T, op harness.Operation, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if all := op.PolicyNote + "\n" + op.Error + "\n" + op.Log; !strings.Contains(all, want) {
			t.Fatalf("the plan doesn't say %q:\n%s", want, all)
		}
	}
}

// start merges a scenario for the first time and approves it: the first apply
// waits for a "yes" even with apply: auto.
func start(t *testing.T, scenario string) *harness.Project {
	t.Helper()
	p := env.NewProject(t, scenario)
	p.Refresh()
	says(t, p.Wait("lambda", "awaiting_yes"), "First apply")
	gone(t, "e2e-"+scenario)
	p.Yes("lambda")
	greets(t, "e2e-"+scenario, "hello")
	return p
}

func TestSimple(t *testing.T) {
	t.Parallel()
	p := start(t, "simple")

	p.Edit(main, `"hello"`, `"hi"`)
	p.Merge("Change the greeting")
	p.Wait("lambda", "applied")
	greets(t, "e2e-simple", "hi")

	lambda(t, "e2e-simple-extra")
	p.Remove("lambda/extra.tf")
	p.Merge("Remove the other function")
	p.Wait("lambda", "applied")
	gone(t, "e2e-simple-extra")
	greets(t, "e2e-simple", "hi")

	p.Remove("lambda")
	p.Merge("Remove all the code")
	p.Wait("lambda", "destroyed")
	gone(t, "e2e-simple")
}

func TestManual(t *testing.T) {
	t.Parallel()
	p := start(t, "manual")

	p.Edit(main, `"hello"`, `"hi"`)
	p.Merge("Change the greeting")
	p.Wait("lambda", "awaiting_yes")
	greets(t, "e2e-manual", "hello") // not before the "yes"
	p.Yes("lambda")
	greets(t, "e2e-manual", "hi")

	p.Edit(main, `"hi"`, `"bye"`)
	p.Merge("Change it again")
	p.No("lambda")
	greets(t, "e2e-manual", "hi")
}

func TestEditScope(t *testing.T) {
	t.Parallel()
	p := start(t, "edit-scope")

	p.Edit(main, `"hello"`, `"hi"`)
	p.Merge("Change an allowed attribute")
	p.Wait("lambda", "applied")
	greets(t, "e2e-edit-scope", "hi")

	p.Edit(main, "= 128", "= 256")
	p.Merge("Change an attribute that isn't allowed")
	says(t, p.Wait("lambda", "blocked"), "changes memory_size, but the editScope only allows environment, description", `attributes: [..., "memory_size"]`)
	if got := lambda(t, "e2e-edit-scope").MemorySize; got != 128 {
		t.Fatalf("blocked, but the memory is %d", got)
	}
	p.Revert()

	// The local may change, but not the attribute that uses it: only the plan shows it.
	p.Edit(main, "timeout = 3", "timeout = 10")
	p.Merge("Change an attribute through a local")
	says(t, p.Wait("lambda", "blocked"), "The plan changes things outside the Application's editScope", "timeout")
	if got := lambda(t, "e2e-edit-scope").Timeout; got != 3 {
		t.Fatalf("blocked, but the timeout is %d", got)
	}
	p.Revert()

	// The rule of the other function's file doesn't limit its attributes.
	p.Edit("lambda/extra.tf", "\n  environment {", "  memory_size      = 256\n\n  environment {")
	p.Merge("Change the same attribute where it is allowed")
	p.Wait("lambda", "applied")
	if got := lambda(t, "e2e-edit-scope-extra").MemorySize; got != 256 {
		t.Fatalf("applied, but the memory is %d", got)
	}
}

func TestEditScopeAndSyncPolicy(t *testing.T) {
	t.Parallel()
	p := start(t, "both")

	p.Edit(main, `"hello"`, `"hi"`)
	p.Merge("Change what is auto")
	p.Wait("lambda", "applied")
	greets(t, "e2e-both", "hi")

	// The plan is applied whole: the strictest rule wins.
	p.Edit(main, `"hi"`, `"hey"`)
	p.Edit(main, "timeout = 3", "timeout = 10")
	p.Merge("Change what is auto and what is manual")
	p.Wait("lambda", "awaiting_yes")
	greets(t, "e2e-both", "hi")
	p.Yes("lambda")
	greets(t, "e2e-both", "hey")
	if got := lambda(t, "e2e-both").Timeout; got != 10 {
		t.Fatalf("applied, but the timeout is %d", got)
	}

	p.Edit(main, "= 128", "= 256")
	p.Merge("Change what is rejected")
	says(t, p.Wait("lambda", "rejected"), "Rejected by the Application's syncPolicy rules")
	if got := lambda(t, "e2e-both").MemorySize; got != 128 {
		t.Fatalf("rejected, but the memory is %d", got)
	}
	p.Revert()

	p.Edit(main, "function_name    = local.name", `function_name    = "${local.name}-2"`)
	p.Merge("Rename it, which would replace it")
	says(t, p.Wait("lambda", "rejected"), "replace")
	lambda(t, "e2e-both")
	gone(t, "e2e-both-2")
	p.Revert()

	// Outside the editScope, what syncPolicy says doesn't matter.
	p.Edit(main, `"hey"`, `"hello again"`)
	p.Edit(main, "  name = local.name\n", "  name = local.name\n  path = \"/e2e/\"\n")
	p.Merge("Change the role too")
	says(t, p.Wait("lambda", "blocked"), "resource.aws_iam_role.this")
	greets(t, "e2e-both", "hey")
}

func TestGroupsAndPromotion(t *testing.T) {
	t.Parallel()
	const sandbox, prod = "lambda@sandbox", "lambda@prod"
	p := env.NewProject(t, "groups")
	p.Refresh()

	// Each group has its own function and its own "yes", in order.
	p.Wait(sandbox, "awaiting_yes")
	if got := p.Items()[prod].Status; got != "waiting" {
		t.Fatalf("prod is %q before sandbox was applied", got)
	}
	p.Yes(sandbox)
	greets(t, "e2e-groups-sandbox", "hello")
	gone(t, "e2e-groups-prod")
	p.Yes(prod)
	greets(t, "e2e-groups-prod", "hello")

	p.Edit(main, `"hello"`, `"hi"`)
	p.Merge("Change the greeting")
	p.Wait(prod, "applied")
	greets(t, "e2e-groups-sandbox", "hi")
	greets(t, "e2e-groups-prod", "hi")

	// What doesn't work in sandbox never gets to prod.
	p.Edit(main, "= 128", "= 256")
	p.Merge("Change what is rejected")
	p.Wait(sandbox, "rejected")
	p.Wait(prod, "skipped")
	if got := lambda(t, "e2e-groups-prod").MemorySize; got != 128 {
		t.Fatalf("skipped, but the memory in prod is %d", got)
	}
}

func TestJob(t *testing.T) {
	t.Parallel()
	p := env.NewProject(t, "job")
	p.Refresh()
	if items := p.Items(); len(items) != 0 {
		t.Fatalf("a merge planned the Application of a Job: %+v", items)
	}

	p.RunJob("nightly", "apply")
	if j := p.WaitJob("nightly", 1); !j.Up {
		t.Fatalf("it isn't up after its apply: %+v", j)
	}
	greets(t, "e2e-job-tools", "hello")
	p.RunJob("nightly", "destroy")
	if j := p.WaitJob("nightly", 2); j.Up {
		t.Fatalf("it is up after its destroy: %+v", j)
	}
	gone(t, "e2e-job-tools")

	// By itself, when its time comes (every minute).
	p.Edit(".towercrane/job.yaml", `"0 0 1 1 *"`, `"* * * * *"`)
	p.Merge("Run it every minute")
	if j := p.WaitJob("nightly", 3); !j.Up || j.Runs[0].Trigger != "schedule" {
		t.Fatalf("its schedule didn't bring it up: %+v", j)
	}
	greets(t, "e2e-job-tools", "hello")
	p.Edit(".towercrane/job.yaml", `"* * * * *"`, `"0 0 1 1 *"`)
	p.Merge("Stop running it every minute")
}
