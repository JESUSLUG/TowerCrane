package iac

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
)

// Integration tests against a real Docker and the runner image:
//
//	docker build -f runner.Dockerfile -t towercrane-runner:latest .
//	TOWERCRANE_DOCKER_TESTS=1 go test ./internal/iac -run Docker -v
//
// They use terraform_data, so no provider is downloaded.
func dockerRunner(t *testing.T) *DockerRunner {
	t.Helper()
	if os.Getenv("TOWERCRANE_DOCKER_TESTS") == "" {
		t.Skip("set TOWERCRANE_DOCKER_TESTS=1 to run the docker runner against a real Docker")
	}
	t.Setenv("TOWERCRANE_RUNNER_NETWORK", "bridge")
	cfg, err := DockerConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Instance = "test-" + t.Name()
	r, err := NewDockerRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Check(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	return r
}

func sandboxRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"env/main.tf":     "resource \"terraform_data\" \"x\" {\n  input = \"hello\"\n}\n",
		".git/config":     "[remote \"origin\"]\n\turl = https://x-access-token:SECRET@github.com/acme/infra\n",
		"env/.terraform/": "",
	}
	for name, content := range files {
		p := filepath.Join(repo, name)
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func runIn(t *testing.T, s Session, script string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := s.Run(context.Background(), Command{Binary: "sh", Args: []string{"-c", script}, Dir: s.Root(), Env: []string{"OP_VAR=op"}}, &out, &out)
	return strings.TrimSpace(out.String()), err
}

func TestDockerSandboxIsLockedDown(t *testing.T) {
	r := dockerRunner(t)
	t.Setenv("TOWERCRANE_TEST_SERVER_SECRET", "leaked")
	s, err := r.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "test-lockdown"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	checks := []struct{ name, script, want string }{
		{"non-root user", "id -u", "10001"},
		{"repository copied", "cat env/main.tf | head -1", `resource "terraform_data" "x" {`},
		{"no git history (credentials in remotes)", "test -e .git && echo present || echo absent", "absent"},
		{"no local .terraform", "test -e env/.terraform && echo present || echo absent", "absent"},
		{"repository writable", "touch env/.probe && echo ok", "ok"},
		{"root filesystem read-only", "touch /probe 2>/dev/null && echo writable || echo read-only", "read-only"},
		{"operation env only", "echo \"[$TOWERCRANE_TEST_SERVER_SECRET][$OP_VAR]\"", "[][op]"},
		{"no capabilities", "grep CapEff /proc/self/status | awk '{print $2}'", "0000000000000000"},
	}
	for _, c := range checks {
		got, err := runIn(t, s, c.script)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q (err %v), want %q", c.name, got, err, c.want)
		}
	}
	if _, err := runIn(t, s, "exit 7"); err == nil {
		t.Error("a failing command must return an error")
	} else if code, ok := exitCode(err); !ok || code != 7 {
		t.Errorf("exit code: %v", err)
	}
}

func TestDockerPlanShowApplyAcrossSessions(t *testing.T) {
	r := dockerRunner(t)
	repo := sandboxRepo(t)
	planFile := filepath.Join(t.TempDir(), "op.tfplan")

	// Plan in one sandbox: the plan file comes back to the server.
	var live bytes.Buffer
	plan := NewExecutor(ExecutorConfig{RepoPath: repo, WorkingDir: "env", PlanFile: planFile, Runner: r, ID: "test-plan", Log: &live})
	res, err := plan.Plan()
	if err != nil || res.HasError {
		t.Fatalf("plan: %v %+v\n%s", err, res, live.String())
	}
	if !res.HasChanges {
		t.Fatalf("want changes:\n%s", res.Output)
	}
	if !strings.Contains(live.String(), "isolated docker sandbox") {
		t.Errorf("the live log should say where it runs:\n%s", live.String())
	}
	changes, err := plan.ShowPlan(planFile)
	if err != nil || len(changes) != 1 || changes[0].Address != "terraform_data.x" {
		t.Fatalf("show in the same session: %v %+v", err, changes)
	}
	plan.Close()
	if info, err := os.Stat(planFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("saved plan on the server: %v %v", info, err)
	}

	// Review and apply in another sandbox (what confirming a plan does).
	apply := NewExecutor(ExecutorConfig{RepoPath: repo, WorkingDir: "env", Runner: r, ID: "test-apply"})
	defer apply.Close()
	changes, err = apply.ShowPlan(planFile)
	if err != nil || len(changes) != 1 {
		t.Fatalf("show in a new session: %v %+v", err, changes)
	}
	out, err := apply.ApplyPlan(planFile)
	if err != nil || out.Error != "" || !out.Changed {
		t.Fatalf("apply: %v %+v", err, out)
	}
}

func TestDockerSessionIsRemovedOnClose(t *testing.T) {
	r := dockerRunner(t)
	s, err := r.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "test-close"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	list, err := r.cli.ContainerList(context.Background(), container.ListOptions{
		All: true, Filters: filters.NewArgs(filters.Arg("label", labelSession+"=test-close")),
	})
	if err != nil || len(list) != 0 {
		t.Fatalf("containers left: %d (%v)", len(list), err)
	}
}

func TestDockerTimeoutEndsTheSandbox(t *testing.T) {
	r := dockerRunner(t)
	t.Setenv("TOWERCRANE_RUN_TIMEOUT", "2s")
	s, err := r.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "test-timeout"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = runIn(t, s, "sleep 60")
	if err == nil || !strings.Contains(err.Error(), "TOWERCRANE_RUN_TIMEOUT") {
		t.Fatalf("err = %v", err)
	}
}

// Local state must survive the sandbox: apply in one, then a plan in a new
// one sees no changes; destroy empties it.
func TestDockerLocalStateSurvivesTheSandbox(t *testing.T) {
	t.Run("default", func(t *testing.T) { localStateSurvives(t, "backend.tf", "", "terraform.tfstate") })
	t.Run("one per group", func(t *testing.T) {
		localStateSurvives(t, "backend.tf", "variable \"towercrane_group\" {\n  type = string\n}\nterraform {\n  backend \"local\" {\n"+
			"    path = \"states/${var.towercrane_group}/terraform.tfstate\"\n  }\n}\n", "states/prod/terraform.tfstate")
	})
	// It runs in the cache folder: the state must land next to the unit.
	t.Run("terragrunt", func(t *testing.T) {
		localStateSurvives(t, "terragrunt.hcl", "terraform {\n  source = \".\"\n}\nremote_state {\n  backend = \"local\"\n"+
			"  generate = {\n    path = \"backend.tf\"\n    if_exists = \"overwrite_terragrunt\"\n  }\n"+
			"  config = {\n    path = \"${get_terragrunt_dir()}/terraform.tfstate\"\n  }\n}\n", "terraform.tfstate")
	})
}

func localStateSurvives(t *testing.T, file, content, stateFile string) {
	r := dockerRunner(t)
	repo := sandboxRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "env", file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	planFile := filepath.Join(t.TempDir(), "op.tfplan")
	cfg := func(id string) ExecutorConfig {
		return ExecutorConfig{RepoPath: repo, WorkingDir: "env", PlanFile: planFile, Runner: r, ID: id, Terragrunt: file == "terragrunt.hcl", Env: []string{"TF_VAR_towercrane_group=prod"}}
	}

	plan := NewExecutor(cfg("state-plan"))
	if res, err := plan.Plan(); err != nil || res.HasError || !res.HasChanges {
		t.Fatalf("first plan: %v %+v", err, res)
	}
	plan.Close()
	apply := NewExecutor(cfg("state-apply"))
	if res, err := apply.ApplyPlan(planFile); err != nil || res.Error != "" {
		t.Fatalf("apply: %v %+v", err, res)
	}
	apply.Close()
	state, err := os.ReadFile(filepath.Join(repo, "env", stateFile))
	if err != nil || !strings.Contains(string(state), "terraform_data") {
		t.Fatalf("the state did not come back to the server's clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "env", ".terraform.lock.hcl")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	again := NewExecutor(cfg("state-replan"))
	res, err := again.Plan()
	again.Close()
	if err != nil || res.HasError || res.HasChanges {
		t.Fatalf("a new sandbox must see the applied state (no changes): %v %+v", err, res)
	}

	destroy := NewExecutor(cfg("state-destroy"))
	defer destroy.Close()
	if res, err := destroy.Destroy(); err != nil || res.Error != "" {
		t.Fatalf("destroy: %v %+v", err, res)
	}
	state, _ = os.ReadFile(filepath.Join(repo, "env", stateFile))
	if strings.Contains(string(state), `"type": "terraform_data"`) {
		t.Fatal("destroy must leave an empty state on the server")
	}
}

// Cleanup at startup removes this instance's leftovers only: never another
// TowerCrane's live sandbox on the same Docker host (found by QA: a second
// instance starting up killed the first one's running plan).
func TestDockerCleanupOnlyTouchesItsOwnLeftovers(t *testing.T) {
	other := dockerRunner(t)
	other.cfg.Instance = "test-other-instance"
	live, err := other.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "other-live"})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	mine := dockerRunner(t)
	mine.cfg.Instance = "test-my-instance"
	leftover, err := mine.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "my-leftover"})
	if err != nil {
		t.Fatal(err)
	}
	defer leftover.Close()

	// "Restart" this instance: a new runner with the same instance ID.
	restarted, err := NewDockerRunner(mine.cfg)
	if err != nil {
		t.Fatal(err)
	}
	restarted.Cleanup(context.Background())

	count := func(session string) int {
		list, err := mine.cli.ContainerList(context.Background(), container.ListOptions{
			All: true, Filters: filters.NewArgs(filters.Arg("label", labelSession+"="+session)),
		})
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if count("other-live") != 1 {
		t.Fatal("cleanup removed another instance's live sandbox")
	}
	if count("my-leftover") != 0 {
		t.Fatal("cleanup left this instance's leftover behind")
	}
	if _, err := runIn(t, live, "echo still-alive"); err != nil {
		t.Fatalf("the other instance's sandbox stopped working: %v", err)
	}
}

// A command killed by the memory limit says so, instead of a bare 137.
func TestDockerOutOfMemoryIsExplained(t *testing.T) {
	t.Setenv("TOWERCRANE_RUNNER_MEMORY", "64m")
	r := dockerRunner(t)
	s, err := r.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "test-oom"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Fill memory past the limit (tail keeps reading /dev/zero into RAM).
	_, err = runIn(t, s, "tail /dev/zero")
	if err == nil || !strings.Contains(err.Error(), "TOWERCRANE_RUNNER_MEMORY") {
		t.Fatalf("err = %v, want the memory limit explained", err)
	}
}

// $HOME is on the work volume: provider caches (hundreds of MB) must not
// fill the small /tmp (found by QA: Terragrunt's cache of the aws provider
// broke init with /tmp as HOME).
func TestDockerHomeIsOnTheWorkVolume(t *testing.T) {
	t.Setenv("TOWERCRANE_RUNNER_TMP_SIZE", "16m")
	r := dockerRunner(t)
	s, err := r.Open(context.Background(), SessionSpec{RepoPath: sandboxRepo(t), ID: "test-home"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := runIn(t, s, `echo "$HOME"; mkdir -p "$HOME/.cache" && head -c 64000000 /dev/zero > "$HOME/.cache/big" && echo wrote-64MB`)
	if err != nil || got != "/work/home\nwrote-64MB" {
		t.Fatalf("got %q (%v): a large cache in $HOME must fit", got, err)
	}
}
