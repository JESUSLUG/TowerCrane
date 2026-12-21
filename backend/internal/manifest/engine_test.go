package manifest

import (
	"strings"
	"testing"
)

func engineFiles(project string) map[string]string {
	head := "apiVersion: towercrane.io/v1alpha1\nkind: "
	return map[string]string{
		"project.yaml": head + "Project\nmetadata:\n  name: p\nspec:\n" + project,
		"group.yaml":   head + "Group\nmetadata:\n  name: test\nspec:\n  cloudAccount: aws\n",
		"vpc.yaml":     head + "Application\nmetadata:\n  name: vpc\nspec:\n  groups: [test]\n  source:\n    path: vpc\n",
		"own.yaml":     head + "Application\nmetadata:\n  name: own\nspec:\n  source:\n    path: own\n    engine: opentofu\n",
	}
}

func TestProjectEngineIsTheDefault(t *testing.T) {
	plain := LoadIn(engineFiles("  description: x\n"), Layout{})
	res := LoadIn(engineFiles("  engine: terraform\n"), Layout{})
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	vpc, own := res.ByName("vpc@test"), res.ByName("own")
	if vpc.EngineName() != EngineTerraform || vpc.ProjectFile != "project.yaml" {
		t.Errorf("vpc inherits the project's engine: %s %q", vpc.EngineName(), vpc.ProjectFile)
	}
	if own.EngineName() != EngineOpenTofu || own.ProjectFile != "" {
		t.Errorf("own keeps its engine: %s %q", own.EngineName(), own.ProjectFile)
	}
	// The PR check compares hashes to say which Applications a change touches.
	if before := plain.ByName("vpc@test"); before.EngineName() != EngineOpenTofu || before.Hash == vpc.Hash {
		t.Errorf("changing the project's engine changes who inherits it: %s", before.EngineName())
	}
	if plain.ByName("own").Hash != own.Hash {
		t.Error("an Application with its own engine is untouched")
	}
}

func TestInvalidProjectEngineNeverFallsBack(t *testing.T) {
	for _, engine := range []string{"terrafrom", "terragrunt", "[opentofu]"} {
		files := engineFiles("  engine: " + engine + "\n")
		if _, err := FindProject(files); err == nil {
			t.Errorf("%s: the Project must be refused", engine)
		}
		res := LoadIn(files, Layout{})
		if res.ByName("vpc@test") != nil {
			t.Errorf("%s: vpc must not run with the default engine", engine)
		}
		if res.ByName("own") == nil {
			t.Errorf("%s: own sets its engine, so it is still valid", engine)
		}
		if len(res.Errors) == 0 || !strings.Contains(res.Errors[0].Error(), "spec.engine") {
			t.Errorf("%s: errors = %v", engine, res.Errors)
		}
	}
}

// Another mistake in project.yaml doesn't change the engine.
func TestProjectEngineSurvivesOtherMistakes(t *testing.T) {
	res := LoadIn(engineFiles("  engine: terraform\n  typo: 1\n"), Layout{})
	if a := res.ByName("vpc@test"); a == nil || a.EngineName() != EngineTerraform {
		t.Errorf("vpc = %+v, errors = %v", a, res.Errors)
	}
}
