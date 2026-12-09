package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

// End-to-end checks of spec.state with the real engine against Floci:
// manifests -> resolveState -> init -backend-config -> plan/apply/destroy,
// then the S3 bucket is read back.
//
//	docker compose up -d floci
//	FLOCI_ENDPOINT=http://localhost:4566 go test ./internal/api -run Floci -v
//
// With TOWERCRANE_DOCKER_TESTS=1 it also runs through the docker runner
// (runner image built, Floci on the towercrane-runner network as floci).
// Uses terraform_data: no provider is downloaded.

const flociCode = `terraform {
  backend "s3" {}
}
resource "terraform_data" "x" {
  input = "hello"
}
`

func flociEndpoint(t *testing.T) string {
	t.Helper()
	ep := os.Getenv("FLOCI_ENDPOINT")
	if ep == "" {
		t.Skip("set FLOCI_ENDPOINT to run against Floci")
	}
	if os.Getenv("TOWERCRANE_TOFU_BIN") == "" {
		if _, err := os.Stat("/usr/bin/tofu"); err != nil {
			t.Skip("tofu not installed")
		}
	}
	return ep
}

func s3Do(t *testing.T, method, url string) string {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s: %d %s", method, url, resp.StatusCode, body)
	}
	return string(body)
}

var keyRe = regexp.MustCompile(`<Key>([^<]*)</Key>`)

func bucketKeys(t *testing.T, endpoint, bucket string) []string {
	t.Helper()
	var keys []string
	for _, m := range keyRe.FindAllStringSubmatch(s3Do(t, "GET", endpoint+"/"+bucket+"?list-type=2"), -1) {
		keys = append(keys, m[1])
	}
	sort.Strings(keys)
	return keys
}

// flociProject writes the code to a repository directory and returns the
// files TowerCrane would read (code + manifests).
func flociProject(t *testing.T, groupState string) (string, map[string]string) {
	t.Helper()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "network/vpc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "network/vpc/main.tf"), []byte(flociCode), 0o644); err != nil {
		t.Fatal(err)
	}
	group := func(name string) string {
		return "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: " + name +
			"\nspec:\n  cloudAccount: floci\n" + groupState
	}
	return repo, map[string]string{
		".towercrane/groups/sandbox.yaml": group("sandbox"),
		".towercrane/groups/prod.yaml":    group("prod"),
		".towercrane/vpc.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: vpc\n" +
			"spec:\n  groups: [sandbox, prod]\n  source:\n    path: network/vpc\n",
		"network/vpc/main.tf": flociCode,
	}
}

func flociState(bucket, extra string) string {
	return "  state:\n    backend: s3\n" + extra + "    config:\n      bucket: " + bucket +
		"\n      use_path_style: true\n      skip_credentials_validation: true\n      skip_requesting_account_id: true\n"
}

type flociRunner struct {
	name     string
	runner   iac.Runner
	endpoint string // as the engine reaches Floci
}

func flociRunners(t *testing.T, hostEndpoint string) []flociRunner {
	t.Helper()
	path := os.Getenv("PATH")
	home := t.TempDir()
	out := []flociRunner{{name: "local", endpoint: hostEndpoint,
		runner: &iac.LocalRunner{BaseEnv: func() []string { return []string{"PATH=" + path, "HOME=" + home} }}}}
	if os.Getenv("TOWERCRANE_DOCKER_TESTS") == "" {
		return out
	}
	t.Setenv("TOWERCRANE_RUNNER_NETWORK", "towercrane-runner")
	cfg, err := iac.DockerConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Instance = "test-state-floci"
	r, err := iac.NewDockerRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Check(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	ep := os.Getenv("FLOCI_SANDBOX_ENDPOINT")
	if ep == "" {
		ep = "http://floci:4566"
	}
	return append(out, flociRunner{name: "docker", runner: r, endpoint: ep})
}

// flociOp runs one plan (+ apply when apply is true) of an instance, the
// way runWith does, and returns whether the plan had changes and the log.
func flociOp(t *testing.T, fr flociRunner, repo string, files map[string]string, instance string, apply bool) (bool, string) {
	t.Helper()
	res := manifest.Load(files)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	app := res.ByName(instance)
	setup, err := resolveState(app, res, files, "qa", "zz-test/infra", isTerragrunt(files, app))
	if err != nil {
		t.Fatalf("%s: %v", instance, err)
	}
	var log bytes.Buffer
	for _, n := range setup.Notes {
		log.WriteString(n + "\n")
	}
	planFile := filepath.Join(t.TempDir(), "plan.tfplan")
	e := iac.NewExecutor(iac.ExecutorConfig{
		RepoPath: repo, WorkingDir: app.Spec.Source.Path, PlanFile: planFile, BackendConfig: setup.BackendConfig,
		Env: []string{"AWS_ACCESS_KEY_ID=test", "AWS_SECRET_ACCESS_KEY=test", "AWS_REGION=us-east-1",
			"AWS_ENDPOINT_URL=" + fr.endpoint},
		Log: &log, Runner: fr.runner, ID: fmt.Sprintf("qa-%d", time.Now().UnixNano()),
	})
	defer e.Close()
	plan, err := e.Plan()
	if err != nil || plan.HasError {
		t.Fatalf("%s %s plan: %v %s\n%s", fr.name, instance, err, plan.Error, log.String())
	}
	if apply && plan.HasChanges {
		res, err := e.ApplyPlan(planFile)
		if err != nil || res.Error != "" {
			t.Fatalf("%s %s apply: %v %s\n%s", fr.name, instance, err, res.Error, log.String())
		}
	}
	return plan.HasChanges, log.String()
}

func TestStatePerGroupWithFloci(t *testing.T) {
	endpoint := flociEndpoint(t)
	for _, fr := range flociRunners(t, endpoint) {
		t.Run(fr.name, func(t *testing.T) {
			bucket := fmt.Sprintf("tc-qa-%d", time.Now().UnixNano())
			s3Do(t, "PUT", endpoint+"/"+bucket)
			repo, files := flociProject(t, flociState(bucket, ""))

			// Both groups run the same directory in the same clone (the local
			// runner keeps .terraform between them: -reconfigure matters).
			for _, inst := range []string{"vpc@sandbox", "vpc@prod"} {
				if changed, log := flociOp(t, fr, repo, files, inst, true); !changed {
					t.Fatalf("%s: the first plan must create the resource\n%s", inst, log)
				}
			}
			want := []string{"qa/prod/vpc/terraform.tfstate", "qa/sandbox/vpc/terraform.tfstate"}
			if got := bucketKeys(t, endpoint, bucket); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("keys = %v, want %v", got, want)
			}
			// Each instance finds its own state again: nothing to change.
			for _, inst := range []string{"vpc@sandbox", "vpc@prod", "vpc@sandbox"} {
				if changed, log := flociOp(t, fr, repo, files, inst, false); changed {
					t.Fatalf("%s: plan after apply must be clean (wrong state read?)\n%s", inst, log)
				}
			}
		})
	}
}

func TestSharedStateWithFloci(t *testing.T) {
	endpoint := flociEndpoint(t)
	for _, fr := range flociRunners(t, endpoint) {
		t.Run(fr.name, func(t *testing.T) {
			bucket := fmt.Sprintf("tc-qa-%d", time.Now().UnixNano())
			s3Do(t, "PUT", endpoint+"/"+bucket)
			state := strings.Replace(flociState(bucket, "    shared: true\n"), "      use_path_style", "      key: shared/vpc.tfstate\n      use_path_style", 1)
			repo, files := flociProject(t, state)

			if changed, _ := flociOp(t, fr, repo, files, "vpc@sandbox", true); !changed {
				t.Fatal("sandbox: the first plan must create the resource")
			}
			changed, log := flociOp(t, fr, repo, files, "vpc@prod", false)
			if changed {
				t.Fatalf("prod shares sandbox's state on purpose: its plan must see the resource\n%s", log)
			}
			if !strings.Contains(log, "State shared on purpose (spec.state.shared) with vpc@sandbox") {
				t.Fatalf("the log must say the state is shared:\n%s", log)
			}
			if got := bucketKeys(t, endpoint, bucket); strings.Join(got, ",") != "shared/vpc.tfstate" {
				t.Fatalf("keys = %v", got)
			}
		})
	}
}
