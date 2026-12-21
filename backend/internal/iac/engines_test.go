package iac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseEngines(t *testing.T) {
	for in, want := range map[string]string{
		"opentofu":                      "opentofu",
		"terraform":                     "terraform",
		" OpenTofu, terragrunt ,":       "opentofu,terragrunt",
		"opentofu,terraform,terragrunt": "opentofu,terraform,terragrunt",
		"opentofu,opentofu":             "opentofu",
	} {
		if got, err := ParseEngines(in); err != nil || got.String() != want {
			t.Errorf("ParseEngines(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for in, msg := range map[string]string{
		"opentofu,terrafrom": `unknown engine "terrafrom"`,
		"tofu":               `unknown engine "tofu"`,
		"terragrunt":         "opentofu is needed",
		",":                  "opentofu is needed",
	} {
		_, err := ParseEngines(in)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("ParseEngines(%q) = %v; want an error with %q", in, err, msg)
		} else if strings.Contains(err.Error(), "terraform") {
			t.Errorf("ParseEngines(%q) suggests an unlisted engine: %v", in, err)
		}
	}
}

func TestEnginesDefault(t *testing.T) {
	t.Setenv(EnginesEnv, "")
	got, err := EnginesFromEnv()
	if err != nil || got.String() != DefaultEngines {
		t.Fatalf("got %v, %v", got, err)
	}
}

// An installed binary isn't enough: the engine must be enabled, both when an
// operation starts and when a session opens (a confirmed plan is applied
// without CheckBinaries).
func TestExecutorRefusesDisabledEngine(t *testing.T) {
	dir := t.TempDir()
	for _, b := range []string{"tofu", "terraform", "terragrunt"} {
		if err := os.WriteFile(filepath.Join(dir, b), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	tests := []struct {
		enabled, engine string
		terragrunt      bool
		want            string // "" = allowed
	}{
		{"", "opentofu", true, ""},
		{"", "terraform", false, "(TOWERCRANE_ENGINES=opentofu,terragrunt): the Application can use another engine"},
		{"opentofu", "opentofu", true, "Terragrunt is not enabled"},
		{"terraform", "", false, "OpenTofu is not enabled"},
		{"opentofu,terraform,terragrunt", "terraform", true, ""},
	}
	for _, tt := range tests {
		t.Setenv(EnginesEnv, tt.enabled)
		e := NewExecutor(ExecutorConfig{RepoPath: t.TempDir(), Engine: tt.engine, Terragrunt: tt.terragrunt})
		_, openErr := e.open()
		for step, err := range map[string]error{"CheckBinaries": e.CheckBinaries(), "open": openErr} {
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("%s %+v: err = %v", step, tt, err)
			}
		}
		e.Close()
	}
}

func TestCheckImageEngines(t *testing.T) {
	label := func(v string) map[string]string { return map[string]string{labelEngines: v} }
	if err := checkImageEngines("img", label("opentofu,terragrunt"), []string{"tofu", "terragrunt"}); err != nil {
		t.Error(err)
	}
	if err := checkImageEngines("img", nil, []string{"terraform"}); err != nil {
		t.Errorf("an image without the label (a custom one) is not judged: %v", err)
	}
	err := checkImageEngines("img", label("opentofu"), []string{"tofu", "terragrunt"})
	if err == nil || !strings.Contains(err.Error(), "rebuild") {
		t.Errorf("an image built without the engine must say to rebuild it: %v", err)
	}
	// runner.Dockerfile refuses unlisted engines: rebuilding would fail.
	err = checkImageEngines("img", label("opentofu"), []string{"terraform"})
	if err == nil || strings.Contains(err.Error(), "rebuild") || !strings.Contains(err.Error(), "TOWERCRANE_RUNNER_IMAGE") {
		t.Errorf("an unlisted engine needs the user's own image: %v", err)
	}
}
