package manifest

import (
	"strings"
	"testing"
)

func stateGroup(name, state string) string {
	return `apiVersion: towercrane.io/v1alpha1
kind: Group
metadata:
  name: ` + name + `
spec:
  cloudAccount: acct-` + name + `
` + state
}

const s3State = `  state:
    backend: s3
    config:
      bucket: acme-tfstate
      region: us-east-1
      use_lockfile: true
`

const vpcApp = `apiVersion: towercrane.io/v1alpha1
kind: Application
metadata:
  name: vpc
spec:
  groups: [sandbox, prod]
  source:
    path: network/vpc
`

func TestGroupStateResolvesPerInstance(t *testing.T) {
	res := Load(map[string]string{
		".towercrane/groups/sandbox.yaml": stateGroup("sandbox", s3State),
		".towercrane/groups/prod.yaml":    stateGroup("prod", s3State),
		".towercrane/vpc.yaml":            vpcApp,
	})
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	prod := res.ByName("vpc@prod")
	if prod == nil || prod.State == nil {
		t.Fatalf("vpc@prod has no state: %+v", prod)
	}
	got := BackendConfig(prod.State.Resolve(prod.StateVarsFor("acme", "acme/infra")))
	want := "bucket=acme-tfstate key=acme/prod/vpc/terraform.tfstate region=us-east-1 use_lockfile=true"
	if strings.Join(got, " ") != want {
		t.Fatalf("backend config:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	loc := prod.State.Location(prod.State.Resolve(prod.StateVarsFor("acme", "acme/infra")))
	if loc != "s3 bucket=acme-tfstate key=acme/prod/vpc/terraform.tfstate" {
		t.Fatalf("location = %q (region and locking aren't where the state is)", loc)
	}
}

func TestApplicationStateWinsOverGroup(t *testing.T) {
	app := vpcApp + `  state:
    backend: s3
    config:
      bucket: legacy
      key: "vpc-{group}.tfstate"
`
	res := Load(map[string]string{
		".towercrane/groups/sandbox.yaml": stateGroup("sandbox", s3State),
		".towercrane/groups/prod.yaml":    stateGroup("prod", s3State),
		".towercrane/vpc.yaml":            app,
	})
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	a := res.ByName("vpc@sandbox")
	if r := a.State.Resolve(a.StateVarsFor("p", "r")); r["bucket"] != "legacy" || r["key"] != "vpc-sandbox.tfstate" {
		t.Fatalf("resolved = %v", r)
	}
}

func TestStateWithoutGroupsDropsGroupSegment(t *testing.T) {
	s := &State{Backend: "s3", Config: map[string]any{"bucket": "b", "endpoint": "http://floci:4566"}}
	r := s.Resolve(StateVars{Project: "p", App: "vpc", Instance: "vpc"})
	if r["key"] != "p/vpc/terraform.tfstate" || r["endpoint"] != "http://floci:4566" {
		t.Fatalf("resolved = %v", r)
	}
}

func TestSharedStateKeyIsRejected(t *testing.T) {
	fixedKey := `  state:
    backend: s3
    config:
      bucket: acme-tfstate
      key: vpc.tfstate
`
	res := Load(map[string]string{
		".towercrane/groups/sandbox.yaml": stateGroup("sandbox", fixedKey),
		".towercrane/groups/prod.yaml":    stateGroup("prod", fixedKey),
		".towercrane/vpc.yaml":            vpcApp,
	})
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error(), "would keep its state where") {
		t.Fatalf("errors = %v", res.Errors)
	}
	if len(res.Apps) != 1 {
		t.Fatalf("only the first instance may stay, got %d", len(res.Apps))
	}
}

func TestInvalidStateIsRejected(t *testing.T) {
	for name, state := range map[string]string{
		"no backend":    "  state:\n    config: {bucket: b}\n",
		"local":         "  state:\n    backend: local\n",
		"placeholder":   "  state:\n    backend: s3\n    config: {key: \"{env}/x\"}\n",
		"nested":        "  state:\n    backend: s3\n    config: {assume_role: {role_arn: x}}\n",
		"secret":        "  state:\n    backend: s3\n    config: {secret_key: x}\n",
		"access key":    "  state:\n    backend: s3\n    config: {access_key: x}\n",
		"unknown field": "  state:\n    backend: s3\n    bucket: b\n",
	} {
		if _, err := ParseGroup("g.yaml", []byte(stateGroup("prod", state))); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	ok := "  state:\n    backend: s3\n    config: {workspace_key_prefix: x, kms_key_id: k, dynamodb_table: t}\n"
	if _, err := ParseGroup("g.yaml", []byte(stateGroup("prod", ok))); err != nil {
		t.Errorf("valid settings refused: %v", err)
	}
}

func TestSharedStateOnPurpose(t *testing.T) {
	shared := `  state:
    backend: s3
    shared: true
    config:
      bucket: acme-tfstate
      key: vpc.tfstate
`
	res := Load(map[string]string{
		".towercrane/groups/sandbox.yaml": stateGroup("sandbox", shared),
		".towercrane/groups/prod.yaml":    stateGroup("prod", shared),
		".towercrane/vpc.yaml":            vpcApp,
	})
	if len(res.Errors) > 0 || len(res.Apps) != 2 {
		t.Fatalf("shared: true on both must be allowed: %v (%d apps)", res.Errors, len(res.Apps))
	}
	if got := res.SharesStateWith(res.ByName("vpc@prod")); len(got) != 1 || got[0] != "vpc@sandbox" {
		t.Fatalf("SharesStateWith = %v", got)
	}

	// Only one side says shared: still refused.
	res = Load(map[string]string{
		".towercrane/groups/sandbox.yaml": stateGroup("sandbox", shared),
		".towercrane/groups/prod.yaml":    stateGroup("prod", strings.Replace(shared, "    shared: true\n", "", 1)),
		".towercrane/vpc.yaml":            vpcApp,
	})
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error(), "shared: true") {
		t.Fatalf("errors = %v", res.Errors)
	}
}

func TestApplicationSharedKeepsGroupBackend(t *testing.T) {
	app := vpcApp + "  state:\n    shared: true\n"
	res := Load(map[string]string{
		".towercrane/groups/sandbox.yaml": stateGroup("sandbox", s3State),
		".towercrane/groups/prod.yaml":    stateGroup("prod", s3State),
		".towercrane/vpc.yaml":            app,
	})
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	a := res.ByName("vpc@prod")
	if a.State.Backend != "s3" || !a.State.IsShared() || a.State.Config["bucket"] != "acme-tfstate" {
		t.Fatalf("state = %+v", a.State)
	}

	if _, err := ParseGroup("g.yaml", []byte(stateGroup("prod", "  state:\n    shared: false\n"))); err == nil {
		t.Error("a state without backend and without shared: true must be refused")
	}
}

func TestStateSecretSettings(t *testing.T) {
	refused := []string{"access_key", "secret_key", "token", "sse_customer_key", "encryption_key", "client_secret",
		"client_certificate_password", "sas_token", "credentials", "oidc_token"}
	for _, k := range refused {
		s := &State{Backend: "s3", Config: map[string]any{k: "x"}}
		if err := s.validate("spec.state"); err == nil {
			t.Errorf("%s must be refused", k)
		}
	}
	allowed := []string{"bucket", "key", "region", "kms_key_id", "kms_encryption_key", "workspace_key_prefix",
		"dynamodb_table", "use_lockfile", "storage_account_name", "container_name", "prefix", "role_arn",
		"skip_credentials_validation", "skip_requesting_account_id", "use_path_style", "oidc_token_file_path", "shared_credentials_files"}
	for _, k := range allowed {
		s := &State{Backend: "s3", Config: map[string]any{k: "x"}}
		if err := s.validate("spec.state"); err != nil {
			t.Errorf("%s must be allowed: %v", k, err)
		}
	}
}

func TestStatePlaceholdersAndScalars(t *testing.T) {
	s := &State{Backend: "gcs", Config: map[string]any{"bucket": "b-{project}", "prefix": "{repo}/{instance}", "n": 3, "on": true}}
	if err := s.validate("spec.state"); err != nil {
		t.Fatal(err)
	}
	r := s.Resolve(StateVars{Project: "acme", Repo: "acme/infra", Group: "prod", App: "vpc", Instance: "vpc@prod"})
	if r["bucket"] != "b-acme" || r["prefix"] != "acme/infra/vpc@prod" || r["n"] != "3" || r["on"] != "true" || r["key"] != "" {
		t.Fatalf("resolved = %v (gcs has no default key)", r)
	}
	if loc := s.Location(r); loc != "gcs bucket=b-acme prefix=acme/infra/vpc@prod" {
		t.Fatalf("location = %q", loc)
	}
	// A backend without identity keys: every setting says where it is.
	h := &State{Backend: "http", Config: map[string]any{"address": "https://x/{app}"}}
	if loc := h.Location(h.Resolve(StateVars{App: "vpc"})); loc != "http address=https://x/vpc" {
		t.Fatalf("http location = %q", loc)
	}
}

func TestGroupStateChangeIsPolicyChange(t *testing.T) {
	load := func(bucket string) string {
		res := Load(map[string]string{
			".towercrane/groups/prod.yaml": stateGroup("prod", "  state:\n    backend: s3\n    config: {bucket: "+bucket+"}\n"),
			".towercrane/vpc.yaml":         strings.Replace(vpcApp, "[sandbox, prod]", "[prod]", 1),
		})
		if len(res.Errors) > 0 {
			t.Fatal(res.Errors)
		}
		return res.ByName("vpc@prod").Hash
	}
	if load("a") == load("b") {
		t.Fatal("changing the group's state must change the instance hash (approvals bind to it)")
	}
}
