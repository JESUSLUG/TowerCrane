package api

import (
	"sort"
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

func TestCodeIsGone(t *testing.T) {
	app := func(p string) *manifest.Application {
		a := &manifest.Application{}
		a.Spec.Source.Path = p
		return a
	}
	files := map[string]string{
		"us-east-1/web/terragrunt.hcl":    "",
		"us-east-1/webapp/terragrunt.hcl": "",
		"us-east-1/vpc/notes.yaml":        "", // YAML is not code
		"modules/web/main.tf":             "",
	}
	cases := []struct {
		path string
		gone bool
	}{
		{"us-east-1/web", false},
		{"./us-east-1/web/", false},
		{"us-east-1/we", true}, // a prefix of another directory doesn't count
		{"us-east-1/vpc", true},
		{"us-east-1/db", true},
		{"", false}, // the repository root never counts as gone
		{".", false},
	}
	for _, c := range cases {
		if got := codeIsGone(app(c.path), files); got != c.gone {
			t.Errorf("codeIsGone(%q) = %v, want %v", c.path, got, c.gone)
		}
	}
}

func TestPruneDepsReverseTheApplyOrder(t *testing.T) {
	mk := func(name string, deps ...string) *manifest.Application {
		a := &manifest.Application{}
		a.Metadata.Name = name
		a.Spec.SyncPolicy.DependsOn = deps
		return a
	}
	pruned := map[string]*manifest.Application{
		"vpc": mk("vpc"),
		"web": mk("web", "vpc", "ecr"), // ecr stays: it doesn't hold anything back
		"dns": mk("dns", "web"),
	}
	got := pruneDeps("vpc", pruned)
	sort.Strings(got)
	if len(got) != 1 || got[0] != "web" {
		t.Errorf("vpc is destroyed after web, got %v", got)
	}
	if got := pruneDeps("web", pruned); len(got) != 1 || got[0] != "dns" {
		t.Errorf("web is destroyed after dns, got %v", got)
	}
	if got := pruneDeps("dns", pruned); len(got) != 0 {
		t.Errorf("nothing removed depends on dns, got %v", got)
	}
}
