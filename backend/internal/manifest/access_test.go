package manifest

import (
	"fmt"
	"strings"
	"testing"
)

func TestProjectAccess(t *testing.T) {
	const head = "apiVersion: towercrane.io/v1alpha1\n"
	load := func(access string) LoadResult {
		files := map[string]string{
			"project.yaml": head + "kind: Project\nmetadata:\n  name: p\nspec:\n  access:\n" + access,
			"dns.yaml":     head + "kind: Application\nmetadata:\n  name: dns\nspec:\n  source:\n    path: dns\n",
			"vpc.yaml":     head + "kind: Application\nmetadata:\n  name: vpc\nspec:\n  groups: [prod]\n  source:\n    path: vpc\n",
			"ecr.yaml":     head + "kind: Application\nmetadata:\n  name: ecr\nspec:\n  groups: [qa, prod]\n  source:\n    path: ecr\n",
		}
		for _, g := range []string{"qa", "prod"} {
			files[g+".yaml"] = head + "kind: Group\nmetadata:\n  name: " + g + "\nspec:\n  cloudAccount: a\n"
		}
		return LoadIn(files, Layout{})
	}
	for rule, want := range map[string]string{
		"{team: '@Acme/Infra', role: approver}":                                 "[{acme/infra approver  }]",
		"{team: a/b, role: member, groups: [qa, prod]}":                         "[{a/b member qa } {a/b member prod }]",
		"{team: a/b, role: member, applications: [ecr, dns]}":                   "[{a/b member qa ecr} {a/b member prod ecr} {a/b member  dns}]",
		"{team: a/b, role: read-only, groups: [qa, prod], applications: [vpc]}": "[{a/b read-only prod vpc}]",
	} {
		if r := load("    - " + rule + "\n"); fmt.Sprint(r.Access) != want || len(r.Errors) > 0 {
			t.Errorf("%s = %v %v, want %s", rule, r.Access, r.Errors, want)
		}
	}
	for rule, want := range map[string]string{
		"{team: infra, role: member}":                                  "org/team-slug",
		"{team: a/b, role: admin}":                                     "TOWERCRANE_ADMINS",
		"{team: a/b, role: owner}":                                     "role must be",
		"{team: a/b, role: member, group: qa}":                         "group",
		"{team: a/b, role: member, groups: [staging]}":                 `no valid Group "staging"`,
		"{team: a/b, role: member, applications: [nope]}":              `no valid Application "nope"`,
		"{team: a/b, role: member, groups: [qa], applications: [vpc]}": `no valid Application "vpc" in qa`,
	} {
		r := load("    - {team: a/b, role: member}\n    - " + rule + "\n")
		if r.AccessErr == nil || !strings.Contains(r.AccessErr.Error(), want) || len(r.Errors) != 1 || len(r.Apps) != 4 {
			t.Errorf("%s: %v %v, want %q and every Application", rule, r.AccessErr, r.Errors, want)
		}
	}
}
