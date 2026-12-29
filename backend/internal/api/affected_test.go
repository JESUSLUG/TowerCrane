package api

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

func TestAffectedApps(t *testing.T) {
	files := map[string]string{
		"root.hcl":                   "",
		"modules/ecr/main.tf":        "resource \"aws_ecr_repository\" \"r\" {}\n",
		"modules/lambda/main.tf":     "resource \"aws_lambda_function\" \"f\" {}\n",
		"sandbox/ecr/terragrunt.hcl": "include \"root\" {\n  path = find_in_parent_folders(\"root.hcl\")\n}\nterraform {\n  source = \"../../modules//ecr\"\n}\n",
		"sandbox/svc/terragrunt.hcl": "include \"root\" {\n  path = find_in_parent_folders(\"root.hcl\")\n}\nterraform {\n  source = \"../../modules//lambda\"\n}\n",
		"prod/ecr/terragrunt.hcl":    "include \"root\" {\n  path = find_in_parent_folders(\"root.hcl\")\n}\nterraform {\n  source = \"../../modules//ecr\"\n}\n",
		".towercrane/groups/sb.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: sb\nspec:\n  cloudAccount: aws\n",
		".towercrane/groups/pr.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: pr\nspec:\n  cloudAccount: aws\n",
		".towercrane/sb/ecr.yaml":    "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: ecr\nspec:\n  groups: [sb]\n  source:\n    path: sandbox/ecr\n",
		".towercrane/sb/svc.yaml":    "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: svc\nspec:\n  groups: [sb]\n  source:\n    path: sandbox/svc\n  syncPolicy:\n    dependsOn: [ecr]\n",
		".towercrane/pr/ecr.yaml":    "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: ecr\nspec:\n  groups: [pr]\n  source:\n    path: prod/ecr\n",
	}
	loaded := manifest.Load(files)
	if len(loaded.Errors) > 0 {
		t.Fatal(loaded.Errors)
	}
	settledAll := db.Settled{ConfigSHA: "old", SourceSHA: "old"}
	inputs := func(settled map[string]db.Settled) []appInputs {
		var out []appInputs
		for _, a := range loaded.Apps {
			st, ok := settled[a.Metadata.Name]
			if !ok {
				st = settledAll
			}
			out = append(out, appInputs{App: a, Files: files, Settled: st, CodeRepo: "acme/cfg", CodeHead: "head"})
		}
		return out
	}
	run := func(changed []string, settled map[string]db.Settled, err error) map[string]string {
		return affectedApps(inputs(settled), "acme/cfg", "head", func(_, _, _ string) ([]string, error) { return changed, err },
			func(file, _ string) (string, error) {
				return strings.Replace(files[file], "cloudAccount: aws", "cloudAccount: old", 1), nil
			})
	}

	r := run([]string{"modules/lambda/main.tf"}, nil, nil)
	if r["svc@sb"] == "" || r["ecr@sb"] != "" || r["ecr@pr"] != "" {
		t.Errorf("only svc uses modules/lambda: %v", r)
	}

	r = run([]string{"sandbox/ecr/terragrunt.hcl"}, nil, nil)
	if r["ecr@sb"] == "" || r["svc@sb"] == "" || r["ecr@pr"] != "" {
		t.Errorf("sandbox ecr and its dependent svc, not prod: %v", r)
	}

	r = run([]string{"root.hcl"}, nil, nil)
	if r["ecr@sb"] == "" || r["svc@sb"] == "" || r["ecr@pr"] == "" {
		t.Errorf("root.hcl touches every unit: %v", r)
	}

	r = run([]string{".towercrane/groups/pr.yaml"}, nil, nil)
	if r["ecr@pr"] == "" || r["ecr@sb"] != "" {
		t.Errorf("a group change plans its Applications only: %v", r)
	}

	r = run([]string{"README.md"}, nil, nil)
	if len(r) != 0 {
		t.Errorf("nothing of theirs changed: %v", r)
	}

	r = run(nil, map[string]db.Settled{"svc@sb": {}}, nil)
	if r["svc@sb"] == "" || len(r) != 1 {
		t.Errorf("never settled -> planned: %v", r)
	}

	r = run([]string{"x"}, nil, errors.New("github down"))
	if len(r) != 3 {
		t.Errorf("compare failed -> plan everything: %v", r)
	}
}

func TestAffectedAppsProjectEngine(t *testing.T) {
	head := "apiVersion: towercrane.io/v1alpha1\nkind: "
	files := map[string]string{
		"project.yaml": head + "Project\nmetadata:\n  name: p\nspec:\n  engine: opentofu\n",
		"a.yaml":       head + "Application\nmetadata:\n  name: a\nspec:\n  source:\n    path: a\n",
		"b.yaml":       head + "Application\nmetadata:\n  name: b\nspec:\n  source:\n    path: b\n    engine: opentofu\n",
	}
	var in []appInputs
	for _, a := range manifest.LoadIn(files, manifest.Layout{}).Apps {
		in = append(in, appInputs{App: a, Files: files, Settled: db.Settled{ConfigSHA: "old", SourceSHA: "old"}, CodeRepo: "acme/cfg", CodeHead: "head"})
	}
	run := func(before string, err error) map[string]string {
		return affectedApps(in, "acme/cfg", "head", func(_, _, _ string) ([]string, error) { return []string{"project.yaml"}, nil },
			func(_, _ string) (string, error) { return before, err })
	}
	if r := run(strings.Replace(files["project.yaml"], "engine: opentofu", "engine: terraform", 1), nil); r["a"] == "" || r["b"] != "" {
		t.Errorf("only a takes its engine from the project: %v", r)
	}
	if r := run(files["project.yaml"]+"  access:\n    - team: acme/x\n      role: member\n", nil); len(r) != 0 {
		t.Errorf("the project changed, but not its engine: %v", r)
	}
	if r := run("", errors.New("github down")); r["a"] == "" || r["b"] != "" {
		t.Errorf("unknown engine -> planned: %v", r)
	}
}

// The code of an Application lives in another repository than its manifest.
func TestAffectedAppsSeparateCodeRepo(t *testing.T) {
	cfg := map[string]string{
		".towercrane/groups/sb.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: sb\nspec:\n  cloudAccount: aws\n",
		".towercrane/svc.yaml":       "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: svc\nspec:\n  groups: [sb]\n  source:\n    repo: acme/apps\n    path: svc\n",
	}
	code := map[string]string{
		"svc/main.tf":     "resource \"aws_lambda_function\" \"f\" {}\n",
		"other/main.tf":   "resource \"aws_s3_bucket\" \"b\" {}\n",
		".towercrane/x.y": "ignored",
	}
	loaded := manifest.Load(cfg)
	in := []appInputs{{App: loaded.ByName("svc@sb"), Files: mergeProjectFiles(cfg, code, manifest.DefaultLayout()),
		Settled: db.Settled{ConfigSHA: "c1", SourceSHA: "a1"}, CodeRepo: "acme/apps", CodeHead: "a2"}}
	changes := map[string][]string{}
	fn := func(repo, base, head string) ([]string, error) { return changes[repo+" "+base+" "+head], nil }

	before := func(string, string) (string, error) {
		return strings.Replace(cfg[".towercrane/svc.yaml"], "path: svc", "path: old", 1), nil
	}

	changes["acme/apps a1 a2"] = []string{"other/main.tf"}
	if r := affectedApps(in, "acme/cfg", "c1", fn, before); len(r) != 0 {
		t.Errorf("another directory of the code repository: %v", r)
	}
	changes["acme/apps a1 a2"] = []string{"svc/main.tf"}
	if r := affectedApps(in, "acme/cfg", "c1", fn, before); r["svc@sb"] == "" {
		t.Errorf("its code changed: %v", r)
	}
	in[0].CodeErr = errors.New("github down")
	if r := affectedApps(in, "acme/cfg", "c1", fn, before); r["svc@sb"] != "could not read acme/apps: planning to be safe" {
		t.Errorf("unreadable code must not look unchanged: %v", r)
	}
	in[0].CodeErr = nil
	changes["acme/apps a1 a2"] = nil
	changes["acme/cfg c1 c2"] = []string{".towercrane/svc.yaml"}
	if r := affectedApps(in, "acme/cfg", "c2", fn, before); r["svc@sb"] != "its manifest changed" {
		t.Errorf("its manifest changed in the configuration repository: %v", r)
	}
	changes["acme/cfg c1 c2"] = []string{"svc/main.tf"} // same path, but in the config repository
	if r := affectedApps(in, "acme/cfg", "c2", fn, before); len(r) != 0 {
		t.Errorf("a file of the configuration repository is not its code: %v", r)
	}
}

// What only decides about a plan starts nothing, unless that Application has
// something pending; and what was already tried waits for a retry or a "yes".
func TestNothingToDeploy(t *testing.T) {
	head := "apiVersion: towercrane.io/v1alpha1\nkind: "
	files := map[string]string{
		"project.yaml": head + "Project\nmetadata:\n  name: p\nspec:\n  cloudAccounts: [aws]\n  access:\n    - team: acme/x\n      role: member\n",
		"ecr.yaml":     head + "Application\nmetadata:\n  name: ecr\nspec:\n  source:\n    path: ecr\n  syncPolicy:\n    apply: auto\n  editScope:\n    all: true\n",
		"web.yaml":     head + "Application\nmetadata:\n  name: web\nspec:\n  source:\n    path: web\n",
		"ecr/main.tf":  "", "web/main.tf": "",
	}
	old := map[string]string{
		"project.yaml": strings.Split(files["project.yaml"], "  access")[0],
		"ecr.yaml":     strings.Split(files["ecr.yaml"], "  syncPolicy")[0],
	}
	apps := manifest.LoadIn(files, manifest.Layout{}).Apps
	item := func(app, status string) *db.RolloutItem {
		return &db.RolloutItem{Application: app, Status: status, SourceSHA: "c1"}
	}
	run := func(pending string, prunes map[string]pruneItem, items []*db.RolloutItem, changed ...string) bool {
		var in []appInputs
		for _, a := range apps {
			st := db.Settled{ConfigSHA: "c1", SourceSHA: "c1"}
			if a.App == pending {
				st = db.Settled{}
			}
			in = append(in, appInputs{App: a, Files: files, Settled: st, CodeRepo: "acme/cfg", CodeHead: "c2"})
		}
		changes := func(_, _, _ string) ([]string, error) { return changed, nil }
		before := func(f, _ string) (string, error) { return old[f], nil }
		ev := &evaluation{configRepo: "acme/cfg", configHead: "c2", projectFile: "project.yaml", inputs: in, prunes: prunes, changes: changes, before: before,
			reasons: affectedApps(in, "acme/cfg", "c2", changes, before), latest: &db.Rollout{CommitSHA: "c1", Status: "running", Items: items}}
		return ev.somethingNew()
	}
	items := []*db.RolloutItem{item("ecr", db.ItemAwaitingYes), item("web", db.ItemFailed)}
	destroy := map[string]pruneItem{"web": {Destroy: true}}
	pruned := []*db.RolloutItem{item("ecr", db.ItemApplied), {Application: "web", Status: db.ItemAwaitingYes, Prune: true}}
	for name, c := range map[string]struct{ got, want bool }{
		"syncPolicy and editScope of a settled one": {run("", nil, items, "ecr.yaml"), false},
		"access, with a failed one":                 {run("web", nil, items, "README.md"), false},
		"syncPolicy of a pending one":               {run("ecr", nil, items, "ecr.yaml"), true},
		"syncPolicy of another than the failed one": {run("web", nil, items, "ecr.yaml"), false},
		"code":              {run("", nil, items, "ecr/main.tf"), true},
		"a new Application": {run("web", nil, items[:1], "README.md"), true},
		"access in project.yaml, with a pending one": {run("web", nil, items, "project.yaml"), false},
		"code just deleted":                          {run("", destroy, items, "web/main.tf"), true},
		"its destroy already waits for a yes":        {run("", destroy, pruned, "README.md"), false},
		"its code is back":                           {run("web", nil, pruned, "README.md"), true},
		"one in the running rollout is gone":         {run("", nil, append(items, item("old", db.ItemWaiting)), "README.md"), true},
	} {
		if c.got != c.want {
			t.Errorf("%s: something new = %v", name, c.got)
		}
	}
	old["project.yaml"] = strings.Replace(files["project.yaml"], "[aws]", "[]", 1)
	if !run("web", nil, items, "project.yaml") {
		t.Error("a cloud account was added to the project: the failed one may work now")
	}
}

// What each commit affects, whatever else was already pending.
func TestAffectedBy(t *testing.T) {
	head := "apiVersion: towercrane.io/v1alpha1\nkind: "
	app := func(name, spec string) string {
		return head + "Application\nmetadata:\n  name: " + name + "\nspec:\n  source:\n    path: " + name + "\n" + spec
	}
	files := map[string]string{
		"vpc.yaml": app("vpc", ""),
		"web.yaml": app("web", "  syncPolicy:\n    dependsOn: [vpc]\n"),
		"dns.yaml": app("dns", "    repo: acme/code\n"),
		"bad.yaml": app("bad", ""),
	}
	// bad never ended well: every rollout plans it again.
	settled := map[string]db.Settled{"vpc": {ConfigSHA: "c1", SourceSHA: "c1"}, "web": {ConfigSHA: "c1", SourceSHA: "c1"}, "dns": {ConfigSHA: "c1", SourceSHA: "s1"}}
	ev := &evaluation{configRepo: "acme/cfg", configHead: "c3", before: func(file, _ string) (string, error) { return files[file], nil }}
	for _, a := range manifest.LoadIn(files, manifest.Layout{}).Apps {
		in := appInputs{App: a, Files: files, Settled: settled[a.Metadata.Name], CodeRepo: "acme/cfg", CodeHead: "c3"}
		if a.Metadata.Name == "dns" {
			in.CodeRepo, in.CodeHead = "acme/code", "s2"
		}
		ev.inputs = append(ev.inputs, in)
	}
	if len(ev.inputs) != 4 {
		t.Fatalf("Applications: %+v", ev.inputs)
	}
	changes := map[string][]string{
		"acme/cfg c1 c2":  {"vpc/main.tf"}, // the code of vpc, deleted
		"acme/cfg c2 c3":  {"web/main.tf", "README.md"},
		"acme/cfg c0 c3":  {"README.md"},
		"acme/code s1 s2": {"dns/main.tf"},
	}
	ev.changes = func(repo, base, head string) ([]string, error) {
		files, ok := changes[repo+" "+base+" "+head]
		if !ok {
			return nil, errors.New("github down")
		}
		return files, nil
	}
	for _, c := range []struct {
		repo, since, sha, want string
	}{
		{"acme/cfg", "c1", "c2", "vpc web"},
		{"acme/cfg", "c2", "c3", "web"},
		{"acme/cfg", "c0", "c3", ""},
		{"acme/code", "s1", "s2", "dns"},
		{"acme/other", "o1", "o2", ""},
		{"acme/cfg", "", "c3", "bad dns vpc web"},   // the first commit
		{"acme/cfg", "c9", "c3", "bad dns vpc web"}, // unknown: said to be safe
	} {
		got := ev.affectedBy(db.RolloutCommit{SHA: c.sha, Since: c.since}, c.repo)
		slices.Sort(got)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s %s..%s affects %q, want %q", c.repo, c.since, c.sha, got, c.want)
		}
	}
}
