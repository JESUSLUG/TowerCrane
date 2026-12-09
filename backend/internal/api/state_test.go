package api

import (
	"strings"
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

func stateFixture(groupState, code string) map[string]string {
	group := func(name string) string {
		return "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: " + name +
			"\nspec:\n  cloudAccount: acct-" + name + "\n" + groupState
	}
	files := map[string]string{
		".towercrane/groups/sandbox.yaml": group("sandbox"),
		".towercrane/groups/prod.yaml":    group("prod"),
		".towercrane/vpc.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: vpc\n" +
			"spec:\n  groups: [sandbox, prod]\n  source:\n    path: network/vpc\n",
		".towercrane/dns.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: dns\n" +
			"spec:\n  group: prod\n  source:\n    path: network/dns\n",
		"network/vpc/main.tf": `resource "aws_vpc" "v" {}`,
		"network/dns/main.tf": `resource "aws_route53_zone" "z" {}`,
	}
	if code != "" {
		files["network/vpc/backend.tf"] = code
	}
	return files
}

const groupS3 = "  state:\n    backend: s3\n    config:\n      bucket: acme-tfstate\n"

func resolveFor(t *testing.T, files map[string]string, instance string) (*stateSetup, error) {
	t.Helper()
	res := manifest.Load(files)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	app := res.ByName(instance)
	if app == nil {
		t.Fatalf("%s not loaded", instance)
	}
	return resolveState(app, res, files, "acme", "acme/infra", isTerragrunt(files, app))
}

func TestStateFromGroupNeedsBackendInCode(t *testing.T) {
	_, err := resolveFor(t, stateFixture(groupS3, ""), "vpc@prod")
	if err == nil || !strings.Contains(err.Error(), `backend "s3" {}`) {
		t.Fatalf("want a hint to declare the backend, got %v", err)
	}
	_, err = resolveFor(t, stateFixture(groupS3, "terraform {\n  backend \"gcs\" {}\n}\n"), "vpc@prod")
	if err == nil || !strings.Contains(err.Error(), `declares "gcs"`) {
		t.Fatalf("want a backend mismatch, got %v", err)
	}

	s, err := resolveFor(t, stateFixture(groupS3, "terraform {\n  backend \"s3\" {}\n}\n"), "vpc@prod")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.BackendConfig, " ") != "bucket=acme-tfstate key=acme/prod/vpc/terraform.tfstate" {
		t.Fatalf("backend config = %v", s.BackendConfig)
	}
	if s.Location != "s3 bucket=acme-tfstate key=acme/prod/vpc/terraform.tfstate" {
		t.Fatalf("location = %q", s.Location)
	}
}

func TestSharedDirectoryWithoutStateIsBlocked(t *testing.T) {
	_, err := resolveFor(t, stateFixture("", ""), "vpc@prod")
	if err == nil || !strings.Contains(err.Error(), "local state") || !strings.Contains(err.Error(), "vpc@sandbox") {
		t.Fatalf("shared local state must be blocked, got %v", err)
	}
	fixed := "terraform {\n  backend \"s3\" {\n    bucket = \"b\"\n    key = \"vpc.tfstate\"\n  }\n}\n"
	_, err = resolveFor(t, stateFixture("", fixed), "vpc@prod")
	if err == nil || !strings.Contains(err.Error(), "fixed in network/vpc/backend.tf") {
		t.Fatalf("shared fixed backend must be blocked, got %v", err)
	}
}

func TestSingleInstanceLocalStateWarns(t *testing.T) {
	s, err := resolveFor(t, stateFixture("", ""), "dns@prod")
	if err != nil {
		t.Fatal(err)
	}
	if s.Location != stateLocal || !strings.Contains(strings.Join(s.Notes, " "), "local") || len(s.BackendConfig) > 0 {
		t.Fatalf("setup = %+v", s)
	}
}

func TestTerragruntKeepsItsRemoteState(t *testing.T) {
	files := stateFixture("", "")
	files["network/vpc/terragrunt.hcl"] = "include \"root\" {\n  path = find_in_parent_folders(\"root.hcl\")\n}\n"
	s, err := resolveFor(t, files, "vpc@prod")
	if err != nil || s.Location != "" || len(s.BackendConfig) > 0 {
		t.Fatalf("terragrunt: %+v %v", s, err)
	}

	files = stateFixture(groupS3, "")
	files["network/vpc/terragrunt.hcl"] = "include \"root\" {\n  path = find_in_parent_folders(\"root.hcl\")\n}\n"
	if _, err := resolveFor(t, files, "vpc@prod"); err == nil || !strings.Contains(err.Error(), "remote_state") {
		t.Fatalf("spec.state on a Terragrunt unit must be refused, got %v", err)
	}
}

func TestSharedDirectoryOnPurpose(t *testing.T) {
	shareAll := func(files map[string]string) {
		files[".towercrane/vpc.yaml"] += "  state:\n    shared: true\n"
	}
	files := stateFixture("", "")
	shareAll(files)
	s, err := resolveFor(t, files, "vpc@prod")
	if err != nil {
		t.Fatalf("shared local state on purpose must be allowed: %v", err)
	}
	notes := strings.Join(s.Notes, "\n")
	if s.Location != stateLocal || !strings.Contains(notes, "shared on purpose") || !strings.Contains(notes, "vpc@sandbox") {
		t.Fatalf("setup = %+v", s)
	}

	// shared: true on one group only: the other instance didn't agree.
	files = stateFixture("", "terraform {\n  backend \"s3\" {\n    bucket = \"b\"\n    key = \"k\"\n  }\n}\n")
	files[".towercrane/groups/prod.yaml"] += "  state:\n    shared: true\n"
	_, err = resolveFor(t, files, "vpc@prod")
	if err == nil || !strings.Contains(err.Error(), "missing on vpc@sandbox") {
		t.Fatalf("want a hint naming vpc@sandbox, got %v", err)
	}
}

func TestEmptyBackendWithoutStateIsExplained(t *testing.T) {
	_, err := resolveFor(t, stateFixture("", "terraform {\n  backend \"s3\" {}\n}\n"), "vpc@prod")
	if err == nil || !strings.Contains(err.Error(), "empty s3 backend") {
		t.Fatalf("want a clear error instead of tofu's, got %v", err)
	}
}

func TestStateFromOtherCodeRepo(t *testing.T) {
	files := stateFixture(groupS3, "terraform {\n  backend \"s3\" {}\n}\n")
	files[".towercrane/vpc.yaml"] = strings.Replace(files[".towercrane/vpc.yaml"], "  source:\n", "  source:\n    repo: acme/network\n", 1)
	files[".towercrane/groups/prod.yaml"] = strings.Replace(files[".towercrane/groups/prod.yaml"], "bucket: acme-tfstate", "bucket: acme-tfstate\n      key: \"{repo}/{instance}.tfstate\"", 1)
	s, err := resolveFor(t, files, "vpc@prod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(s.BackendConfig, " "), "key=acme/network/vpc@prod.tfstate") {
		t.Fatalf("{repo} must be the code repository: %v", s.BackendConfig)
	}
}
