package tfmap

import (
	"reflect"
	"strings"
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

func TestChangedPaths(t *testing.T) {
	before := map[string]any{
		"id": "i-1", "instance_type": "t3.micro", "ami": "ami-1",
		"tags":    map[string]any{"Name": "web", "Owner": "a"},
		"ingress": []any{map[string]any{"from_port": 80.0, "to_port": 80.0}},
		"same":    []any{1.0, 2.0},
	}
	after := map[string]any{
		"instance_type": "t3.small", "ami": "ami-1",
		"tags":    map[string]any{"Name": "web", "Owner": "b"},
		"ingress": []any{map[string]any{"from_port": 443.0, "to_port": 80.0}},
		"same":    []any{1.0, 2.0},
	}
	unknown := map[string]any{"id": true, "tags": map[string]any{}}
	got := changedPaths(before, after, unknown)
	want := []string{"id", "ingress.from_port", "instance_type", "tags.Owner"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("changedPaths = %v, want %v", got, want)
	}
	if got := changedPaths(map[string]any{"l": []any{1.0}}, map[string]any{"l": []any{1.0, 2.0}}, nil); !reflect.DeepEqual(got, []string{"l"}) {
		t.Errorf("a list that grew changes as a whole, got %v", got)
	}
}

func TestPlanAttributesOnlyCountConfiguredOnes(t *testing.T) {
	// From the real plan in iac/testdata: a replace whose id is unknown
	// (computed) and an update whose output is unknown (computed).
	replace := PlanChange{Action: manifest.ActionReplace, Detailed: true, ConfigKeys: []string{"triggers"},
		Before:       map[string]any{"id": "868", "triggers": map[string]any{"a": "a", "b": "fixed"}},
		After:        map[string]any{"triggers": map[string]any{"a": "b", "b": "fixed"}},
		AfterUnknown: map[string]any{"id": true, "triggers": map[string]any{}}}
	if got := PlanAttributes(replace); !reflect.DeepEqual(got, []string{"triggers.a"}) {
		t.Errorf("replace: %v", got)
	}
	update := PlanChange{Action: manifest.ActionUpdate, Detailed: true, ConfigKeys: []string{"input"},
		Before:       map[string]any{"id": "6e", "input": map[string]any{"x": "a", "y": []any{1.0, 2.0}}, "output": map[string]any{"x": "a"}},
		After:        map[string]any{"id": "6e", "input": map[string]any{"x": "b", "y": []any{1.0, 2.0}}},
		AfterUnknown: map[string]any{"input": map[string]any{"y": []any{false, false}}, "output": true}}
	if got := PlanAttributes(update); !reflect.DeepEqual(got, []string{"input.x"}) {
		t.Errorf("update: %v", got)
	}
}

func TestAttrMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, path string
		want          bool
	}{
		{"tags", "tags", true},
		{"tags", "tags.Owner", true},
		{"tags.Owner", "tags", false},
		{"tags", "tags_all", false},
		{"ingress.*", "ingress.from_port", true},
		{"*_port", "ingress.from_port", true},
		{"instance_type", "instance_type", true},
	} {
		if got := attrMatch(c.pattern, c.path); got != c.want {
			t.Errorf("attrMatch(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
}

func webInstance(path, attrs string) *manifest.Application {
	return mustApp(path, "    rules:\n      - files: [\"modules/web/main.tf\"]\n        blocks: [\"resource.aws_instance.web\"]\n"+attrs)
}

func mustApp(path, editScope string) *manifest.Application {
	m := "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: x\nspec:\n  source:\n    path: " + path + "\n  editScope:\n" + editScope
	a, err := manifest.Parse(".towercrane/x.yaml", []byte(m))
	if err != nil {
		panic(err)
	}
	return a
}

func TestPlanGateLimitsAttributes(t *testing.T) {
	files := webUnitRepo(webInputs)
	update := func(attrs ...string) PlanChange {
		before, after := map[string]any{}, map[string]any{}
		for _, a := range attrs {
			before[a], after[a] = "old", "new"
		}
		return PlanChange{Address: "aws_instance.web", Action: manifest.ActionUpdate, Detailed: true,
			Before: before, After: after, ConfigKeys: []string{"subnet_id", "user_data", "ami"}}
	}

	// The user's case: inputs.environment reaches the instance, and only its
	// user_data may change.
	env := mustApp("us-east-1/web", "    rules:\n      - files: [\"us-east-1/web/terragrunt.hcl\"]\n        blocks: [\"inputs.environment\"]\n        dependents: true\n        attributes: [\"user_data\"]\n")
	if v := PlanGate(env, files, []PlanChange{update("user_data")}); len(v) != 0 {
		t.Errorf("user_data is allowed, got %v", v)
	}
	v := PlanGate(env, files, []PlanChange{update("user_data", "ami")})
	if len(v) != 1 || v[0].Kind != ViolationAttributeNotInScope || !reflect.DeepEqual(v[0].Attributes, []string{"ami"}) {
		t.Fatalf("ami is refused, got %+v", v)
	}
	if !strings.Contains(v[0].Message, "changing ami, but the editScope only allows user_data") {
		t.Errorf("message: %s", v[0].Message)
	}
	if s := Suggest(env, v); !strings.Contains(s, `attributes: [..., "ami"]`) {
		t.Errorf("suggestion: %s", s)
	}
	// A replace caused by user_data: id/arn/public_ip are computed, not configured.
	replace := update("user_data")
	replace.Action = manifest.ActionReplace
	replace.AfterUnknown = map[string]any{"id": true, "arn": true, "public_ip": true}
	if v := PlanGate(env, files, []PlanChange{replace}); len(v) != 0 {
		t.Errorf("a replace through user_data is allowed (syncPolicy decides on replaces), got %v", v)
	}
	// Creating or deleting it is more than changing an attribute.
	create := PlanChange{Address: "aws_instance.web", Action: manifest.ActionCreate, Detailed: true}
	if v := PlanGate(env, files, []PlanChange{create}); len(v) != 1 || v[0].Kind != ViolationAttributeNotInScope {
		t.Errorf("creating it is not allowed by an attribute rule, got %v", v)
	}
	// Without attribute values TowerCrane fails closed.
	if v := PlanGate(env, files, []PlanChange{{Address: "aws_instance.web", Action: manifest.ActionUpdate}}); len(v) != 1 {
		t.Errorf("no attribute values: blocked, got %v", v)
	}
	// What the rule doesn't reach is still out of scope.
	if v := PlanGate(env, files, []PlanChange{{Address: "aws_security_group.web", Action: manifest.ActionUpdate}}); len(v) != 1 || v[0].Kind != ViolationPlanOutOfScope {
		t.Errorf("the security group is out of scope, got %v", v)
	}

	// exclude: anything but ami.
	noAMI := webInstance("modules/web", "        exclude: [\"ami\"]\n")
	if v := PlanGate(noAMI, map[string]string{"modules/web/main.tf": files["modules/web/main.tf"]}, []PlanChange{update("user_data", "subnet_id")}); len(v) != 0 {
		t.Errorf("anything but ami, got %v", v)
	}
	if v := PlanGate(noAMI, map[string]string{"modules/web/main.tf": files["modules/web/main.tf"]}, []PlanChange{update("ami")}); len(v) != 1 {
		t.Errorf("ami is excluded, got %v", v)
	}

	// Another rule allowing the whole resource wins.
	both := mustApp("us-east-1/web", "    rules:\n      - files: [\"us-east-1/web/terragrunt.hcl\"]\n        blocks: [\"inputs.environment\"]\n        dependents: true\n        attributes: [\"user_data\"]\n      - files: [\"modules/web/main.tf\"]\n        blocks: [\"resource.aws_instance.web\"]\n")
	if v := PlanGate(both, files, []PlanChange{update("ami")}); len(v) != 0 {
		t.Errorf("a rule without attribute limits allows the whole resource, got %v", v)
	}
}

func TestDiffGateLimitsLiteralAttributes(t *testing.T) {
	old := map[string]string{"modules/web/main.tf": `resource "aws_instance" "web" {
  instance_type = "t3.micro"
  ami           = "ami-1"
  tags = {
    Owner = "a"
    Name  = "web"
  }
}
`}
	edit := func(from, to string) map[string]string {
		return map[string]string{"modules/web/main.tf": strings.Replace(old["modules/web/main.tf"], from, to, 1)}
	}
	app := webInstance("modules/web", "        attributes: [\"instance_type\", \"tags.Owner\"]\n")
	changed := []string{"modules/web/main.tf"}

	if v := DiffGate(app, old, edit(`"t3.micro"`, `"t3.small"`), changed); len(v) != 0 {
		t.Errorf("instance_type is allowed, got %v", v)
	}
	v := DiffGate(app, old, edit(`"ami-1"`, `"ami-2"`), changed)
	if len(v) != 1 || v[0].Kind != ViolationAttributeNotInScope || !reflect.DeepEqual(v[0].Attributes, []string{"ami"}) {
		t.Errorf("ami is refused in the diff, got %+v", v)
	}
	// tags.Owner allowed: a tags change goes to the plan check, which sees the key.
	if v := DiffGate(app, old, edit(`Owner = "a"`, `Owner = "b"`), changed); len(v) != 0 {
		t.Errorf("a tags change is left to the plan (tags.Owner allowed), got %v", v)
	}
	// Removing tags: the plan won't see it any more, so the diff needs tags whole.
	removed := map[string]string{"modules/web/main.tf": "resource \"aws_instance\" \"web\" {\n  instance_type = \"t3.micro\"\n  ami           = \"ami-1\"\n}\n"}
	if v := DiffGate(app, old, removed, changed); len(v) != 1 || v[0].Attributes[0] != "tags" {
		t.Errorf("removing tags needs tags allowed whole, got %v", v)
	}
}

func TestAttributePatternsAreValidated(t *testing.T) {
	m := "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: x\nspec:\n  source:\n    path: p\n  editScope:\n    rules:\n      - files: [\"p/*.tf\"]\n        blocks: [\"*\"]\n        attributes: [\"bad attr\"]\n"
	if _, err := manifest.Parse(".towercrane/x.yaml", []byte(m)); err == nil || !strings.Contains(err.Error(), "attributes") {
		t.Errorf("an invalid attribute pattern must be rejected, got %v", err)
	}
}
