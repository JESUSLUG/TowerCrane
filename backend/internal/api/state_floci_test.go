package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
)

// End-to-end checks of where the state goes with the real engine against
// Floci: the code's backend uses the group's variable, TowerCrane reads the
// location after init, then the S3 bucket is read back.
//
//	docker compose up -d floci
//	FLOCI_ENDPOINT=http://localhost:4566 go test ./internal/api -run Floci -v
//
// With TOWERCRANE_DOCKER_TESTS=1 it also runs through the docker runner
// (runner image built, Floci on the towercrane-runner network as floci).
// Uses terraform_data: no provider is downloaded.

const flociResource = "resource \"terraform_data\" \"x\" {\n  input = \"hello\"\n}\n"

const flociS3 = `bucket                      = "BUCKET"
    region                      = "us-east-1"
    use_path_style              = true
    skip_credentials_validation = true
    skip_requesting_account_id  = true
    skip_metadata_api_check     = true
`

func flociEndpoint(t *testing.T) string {
	t.Helper()
	ep := os.Getenv("FLOCI_ENDPOINT")
	if ep == "" {
		t.Skip("set FLOCI_ENDPOINT to run against Floci")
	}
	if os.Getenv("TOWERCRANE_TOFU_BIN") == "" {
		if _, err := exec.LookPath("tofu"); err != nil {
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

// flociOp runs one plan (and apply) of an instance the way runWith does, and
// returns whether the plan had changes and where its state is.
func flociOp(t *testing.T, fr flociRunner, repo, group string, terragrunt, apply bool) (bool, string) {
	t.Helper()
	var log bytes.Buffer
	planFile := filepath.Join(t.TempDir(), "plan.tfplan")
	e := iac.NewExecutor(iac.ExecutorConfig{
		RepoPath: repo, WorkingDir: "vpc", PlanFile: planFile, Terragrunt: terragrunt,
		Env: []string{"AWS_ACCESS_KEY_ID=test", "AWS_SECRET_ACCESS_KEY=test", "AWS_REGION=us-east-1",
			"AWS_ENDPOINT_URL=" + fr.endpoint, "TOWERCRANE_GROUP=" + group, "TF_VAR_towercrane_group=" + group},
		Log: &log, Runner: fr.runner, ID: fmt.Sprintf("qa-%d", time.Now().UnixNano()),
	})
	defer e.Close()
	b, err := e.Init()
	if err != nil {
		t.Fatalf("%s %s init: %v\n%s", fr.name, group, err, log.String())
	}
	location, _ := stateLocation(b, "acme/infra")
	plan, err := e.Plan()
	if err != nil || plan.HasError {
		t.Fatalf("%s %s plan: %v\n%s", fr.name, group, err, log.String())
	}
	if apply && plan.HasChanges {
		res, err := e.ApplyPlan(planFile)
		if err != nil || res.Error != "" {
			t.Fatalf("%s %s apply: %v\n%s", fr.name, group, err, log.String())
		}
	}
	return plan.HasChanges, location
}

func TestStatePerGroupWithFloci(t *testing.T) {
	endpoint := flociEndpoint(t)
	for _, fr := range flociRunners(t, endpoint) {
		for _, terragrunt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/terragrunt=%v", fr.name, terragrunt), func(t *testing.T) {
				bucket := fmt.Sprintf("tc-qa-%d", time.Now().UnixNano())
				s3Do(t, "PUT", endpoint+"/"+bucket)
				settings := strings.Replace(flociS3, "BUCKET", bucket, 1)
				files := map[string]string{"main.tf": flociResource, "backend.tf": "variable \"towercrane_group\" {\n  type = string\n}\n" +
					"terraform {\n  backend \"s3\" {\n    key = \"${var.towercrane_group}/vpc.tfstate\"\n    " + settings + "  }\n}\n"}
				if terragrunt {
					files = map[string]string{"main.tf": flociResource, "terragrunt.hcl": "remote_state {\n  backend = \"s3\"\n" +
						"  disable_init = true\n" + // the bucket exists
						"  generate = {\n    path = \"backend.tf\"\n    if_exists = \"overwrite\"\n  }\n" +
						"  config = {\n    key = \"${get_env(\"TOWERCRANE_GROUP\")}/vpc.tfstate\"\n    " + settings + "  }\n}\n"}
				}
				repo := t.TempDir()
				if err := os.MkdirAll(filepath.Join(repo, "vpc"), 0o755); err != nil {
					t.Fatal(err)
				}
				for name, content := range files {
					if err := os.WriteFile(filepath.Join(repo, "vpc", name), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				// The local runner keeps .terraform between both groups.
				for _, group := range []string{"sandbox", "prod"} {
					changed, location := flociOp(t, fr, repo, group, terragrunt, true)
					if want := "s3 bucket=" + bucket + " key=" + group + "/vpc.tfstate"; !changed || location != want {
						t.Fatalf("%s: changed=%v location=%q, want %q", group, changed, location, want)
					}
				}
				if got := strings.Join(bucketKeys(t, endpoint, bucket), ","); got != "prod/vpc.tfstate,sandbox/vpc.tfstate" {
					t.Fatalf("keys = %s", got)
				}
				for _, group := range []string{"sandbox", "prod"} {
					if changed, _ := flociOp(t, fr, repo, group, terragrunt, false); changed {
						t.Fatalf("%s: plan after apply must be clean (wrong state read?)", group)
					}
				}
			})
		}
	}
}
