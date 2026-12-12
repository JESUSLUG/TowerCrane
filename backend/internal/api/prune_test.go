package api

import (
	"strings"
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

func TestPruneBlocker(t *testing.T) {
	app := func(name, path, repo string) string {
		m := "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: " + name + "\nspec:\n  source:\n    path: " + path + "\n"
		if repo != "" {
			m += "    repo: " + repo + "\n"
		}
		return m
	}
	old := manifest.Load(map[string]string{".towercrane/web.yaml": app("web", "us-east-1/web", "acme/apps")}).ByName("web")
	if old == nil {
		t.Fatal("old manifest not loaded")
	}
	cases := []struct {
		name string
		head map[string]string
		want string // "" = may be destroyed; otherwise part of the reason
	}{
		{"removed", map[string]string{".towercrane/vpc.yaml": app("vpc", "us-east-1/vpc", "acme/infra")}, ""},
		{"nothing left: like Argo's allowEmpty false", map[string]string{}, "no Application"},
		{"back in the manifests", map[string]string{".towercrane/web.yaml": app("web", "us-east-1/web", "acme/apps")}, "again"},
		{"renamed: same code", map[string]string{".towercrane/site.yaml": app("site", "us-east-1/web", "acme/apps")}, "same code"},
		{"same path in another repo", map[string]string{".towercrane/site.yaml": app("site", "us-east-1/web", "acme/other")}, ""},
		{"an invalid manifest", map[string]string{".towercrane/broken.yaml": "kind: ["}, "invalid"},
	}
	groups := func(names ...string) map[string]string {
		files := map[string]string{}
		for _, g := range names {
			files[".towercrane/groups/"+g+".yaml"] = "apiVersion: towercrane.io/v1alpha1\nkind: Group\nmetadata:\n  name: " + g + "\nspec:\n  cloudAccount: aws\n"
		}
		return files
	}
	shared := func(list string) map[string]string {
		files := groups("sandbox", "prod")
		files[".towercrane/web.yaml"] = "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: web\nspec:\n  groups: [" + list + "]\n  source:\n    path: web\n"
		return files
	}
	prod := manifest.Load(shared("sandbox, prod")).ByName("web@prod")
	if prod == nil {
		t.Fatal("web@prod not loaded")
	}
	if why := pruneBlocker(manifest.Load(shared("sandbox")), prod, "acme/cfg"); why != "" {
		t.Errorf("removing prod from spec.groups destroys web@prod (sandbox has its own state), got %q", why)
	}
	renamed := shared("prod")
	renamed[".towercrane/web.yaml"] = strings.Replace(renamed[".towercrane/web.yaml"], "name: web", "name: site", 1)
	if why := pruneBlocker(manifest.Load(renamed), prod, "acme/cfg"); !strings.Contains(why, "same code") {
		t.Errorf("renamed in the same group: must not be destroyed, got %q", why)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := pruneBlocker(manifest.Load(c.head), old, "acme/cfg")
			if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("pruneBlocker = %q, want %q", got, c.want)
			}
		})
	}
}
