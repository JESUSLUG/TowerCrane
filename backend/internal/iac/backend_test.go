package iac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeRunner struct {
	LocalRunner
	name string
}

func (r *fakeRunner) Name() string { return r.name }

// initWith runs Init with a tofu that records backend (nothing when empty).
func initWith(t *testing.T, repo, backend, runner string) (*Backend, error) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "tofu")
	script := "#!/bin/sh\nmkdir -p .terraform\n"
	if backend != "" {
		script += "echo '" + backend + "' > .terraform/terraform.tfstate\n"
	}
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOWERCRANE_TOFU_BIN", bin)
	e := NewExecutor(ExecutorConfig{RepoPath: repo, WorkingDir: "vpc", Env: []string{"PATH=" + os.Getenv("PATH")}, Runner: &fakeRunner{name: runner}})
	defer e.Close()
	return e.Init()
}

func TestInitReadsTheBackend(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "vpc"), 0o755); err != nil {
		t.Fatal(err)
	}
	local := func(p string) string { return `{"backend":{"type":"local","config":{"path":"` + p + `"}}}` }

	b, err := initWith(t, repo, `{"backend":{"type":"s3","config":{"bucket":"b"}}}`, "local")
	if err != nil || b.Type != "s3" || b.Config["bucket"] != "b" {
		t.Fatalf("s3: %+v %v", b, err)
	}
	// The backend was removed from the code: what the previous init
	// recorded must not count.
	b, err = initWith(t, repo, "", "local")
	if err != nil || b.Type != "local" || b.LocalPath != "vpc/terraform.tfstate" {
		t.Fatalf("no backend: %+v %v", b, err)
	}
	b, err = initWith(t, repo, local("states/prod/terraform.tfstate"), "copy")
	if err != nil || b.LocalPath != "vpc/states/prod/terraform.tfstate" {
		t.Fatalf("local path: %+v %v", b, err)
	}
	if b, err = initWith(t, repo, local("/srv/x.tfstate"), "local"); err != nil || b.LocalPath != "/srv/x.tfstate" {
		t.Fatalf("outside the repository: %+v %v", b, err)
	}
	for p, want := range map[string]string{"/srv/x.tfstate": "lost after the operation", "../../x.tfstate": "lost after the operation", "vpc.state": ".tfstate"} {
		if _, err := initWith(t, repo, local(p), "copy"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", p, want, err)
		}
	}
}

func TestNoLinks(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if NoLinks(root, "out/x/") == nil {
		t.Error("a link must be refused")
	}
	if err := NoLinks(root, "vpc/states/"); err != nil {
		t.Error(err)
	}
}
