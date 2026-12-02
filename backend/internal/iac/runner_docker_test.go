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
