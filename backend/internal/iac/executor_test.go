package iac

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalRunCopiesOutput(t *testing.T) {
	s := &localSession{}
	var out, errBuf bytes.Buffer
	err := s.Run(context.Background(), Command{Binary: "sh", Args: []string{"-c", "echo to-stdout; echo to-stderr >&2"}}, &out, &errBuf)
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "to-stdout\n" || errBuf.String() != "to-stderr\n" {
		t.Fatalf("buffers: %q %q", out.String(), errBuf.String())
	}
}

func TestLocalRunNeverInheritsTheServerEnvironment(t *testing.T) {
	t.Setenv("TOWERCRANE_TEST_SECRET", "leaked")
	s := &localSession{base: []string{"PATH=" + os.Getenv("PATH")}}
	var out bytes.Buffer
	err := s.Run(context.Background(), Command{Binary: "sh", Args: []string{"-c", "echo \"[$TOWERCRANE_TEST_SECRET][$OP]\""}, Env: []string{"OP=yes"}}, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "[][yes]" {
		t.Fatalf("got %q: the server environment leaked or the operation's is missing", got)
	}
}

func TestLocalRunExitError(t *testing.T) {
	s := &localSession{}
	err := s.Run(context.Background(), Command{Binary: "sh", Args: []string{"-c", "exit 3"}}, nil, nil)
	if code, ok := exitCode(err); !ok || code != 3 {
		t.Fatalf("err = %v, want exit status 3", err)
	}
}

// fakeTofu installs a "tofu" that records its calls, writes -out files and
// exits 2 on plan (changes), like the real one with -detailed-exitcode.
func fakeTofu(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
echo "tofu $*"
case "$1" in
  plan)
    for a in "$@"; do case "$a" in -out=*) echo saved > "${a#-out=}";; esac; done
    echo "  # aws_s3_bucket.b will be created"
    exit 2;;
esac
`
	bin := filepath.Join(dir, "tofu")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOWERCRANE_TOFU_BIN", bin)
	return dir
}

func TestPlanThroughTheRunner(t *testing.T) {
	fakeTofu(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "env"), 0o755); err != nil {
		t.Fatal(err)
	}
	planFile := filepath.Join(t.TempDir(), "op.tfplan")
	var live bytes.Buffer
	e := NewExecutor(ExecutorConfig{
		RepoPath: repo, WorkingDir: "env", PlanFile: planFile, Log: &live,
		Runner: &LocalRunner{BaseEnv: func() []string { return []string{"PATH=" + os.Getenv("PATH")} }},
	})
	defer e.Close()

	res, err := e.Plan()
	if err != nil || res.HasError {
		t.Fatalf("plan: %v %+v", err, res)
	}
	if !res.HasChanges || len(res.Changes) == 0 {
		t.Fatalf("exit status 2 must mean changes: %+v", res)
	}
	if data, _ := os.ReadFile(planFile); strings.TrimSpace(string(data)) != "saved" {
		t.Fatalf("the plan was not saved to %s", planFile)
	}
	for _, want := range []string{"$ tofu init", "$ tofu plan", "will be created"} {
		if !strings.Contains(live.String(), want) {
			t.Errorf("live log misses %q:\n%s", want, live.String())
		}
	}
}

func TestDestroyPlan(t *testing.T) {
	fakeTofu(t)
	repo := t.TempDir()
	var live bytes.Buffer
	e := NewExecutor(ExecutorConfig{
		RepoPath: repo, PlanFile: filepath.Join(t.TempDir(), "op.tfplan"), Log: &live, DestroyPlan: true,
		Runner: &LocalRunner{BaseEnv: func() []string { return []string{"PATH=" + os.Getenv("PATH")} }},
	})
	defer e.Close()
	if res, err := e.Plan(); err != nil || res.HasError {
		t.Fatalf("plan: %v %+v", err, res)
	}
	if !strings.Contains(live.String(), " -destroy") {
		t.Errorf("a destroy plan must run plan -destroy:\n%s", live.String())
	}
}

func TestPlanMissingWorkingDir(t *testing.T) {
	e := NewExecutor(ExecutorConfig{RepoPath: t.TempDir(), WorkingDir: "nope"})
	if _, err := e.Plan(); err == nil {
		t.Fatal("want an error for a missing working directory")
	}
}

func TestRunnerFromEnv(t *testing.T) {
	t.Setenv("TOWERCRANE_RUNNER", "")
	if r, err := NewRunnerFromEnv(nil, "test"); err != nil || r.Name() != "local" {
		t.Fatalf("default: %v %v", r, err)
	}
	t.Setenv("TOWERCRANE_RUNNER", "ssh")
	if _, err := NewRunnerFromEnv(nil, "test"); err == nil {
		t.Fatal("an unknown runner must be refused")
	}
}

func TestDockerConfigFromEnv(t *testing.T) {
	t.Setenv("TOWERCRANE_RUNNER_MEMORY", "1g")
	t.Setenv("TOWERCRANE_RUNNER_CPUS", "1.5")
	cfg, err := DockerConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Memory != 1<<30 || cfg.CPUs != 1.5 || cfg.Image == "" || cfg.Network == "" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if _, _, err := parseUser("0:0"); err == nil {
		t.Fatal("root must be refused")
	}
	t.Setenv("TOWERCRANE_RUNNER_CPUS", "-1")
	if _, err := DockerConfigFromEnv(); err == nil {
		t.Fatal("negative CPUs must be refused")
	}
}

func TestInitFillsInTheBackend(t *testing.T) {
	fakeTofu(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "env"), 0o755); err != nil {
		t.Fatal(err)
	}
	var live bytes.Buffer
	e := NewExecutor(ExecutorConfig{
		RepoPath: repo, WorkingDir: "env", PlanFile: filepath.Join(t.TempDir(), "p"), Log: &live,
		BackendConfig: []string{"bucket=acme", "key=prod/vpc/terraform.tfstate"},
		Runner:        &LocalRunner{BaseEnv: func() []string { return []string{"PATH=" + os.Getenv("PATH")} }},
	})
	defer e.Close()
	if _, err := e.Plan(); err != nil {
		t.Fatal(err)
	}
	want := "tofu init -input=false -no-color -reconfigure -backend-config=bucket=acme -backend-config=key=prod/vpc/terraform.tfstate"
	if !strings.Contains(live.String(), want) {
		t.Fatalf("init call not found:\n%s", live.String())
	}
}
