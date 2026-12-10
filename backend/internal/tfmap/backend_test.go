package tfmap

import "testing"

func TestFindBackend(t *testing.T) {
	files := map[string]string{
		"env/main.tf":           `resource "aws_s3_bucket" "b" {}`,
		"env/backend.tf":        "terraform {\n  required_version = \">= 1.8\"\n  backend \"s3\" {}\n}\n",
		"env/modules/x/main.tf": "terraform {\n  backend \"gcs\" {}\n}\n",
		"other/main.tf":         `resource "aws_s3_bucket" "b" {}`,
		"cloudy/main.tf":        "terraform {\n  cloud {\n    organization = \"acme\"\n  }\n}\n",
		"twice/a.tf":            "terraform {\n  backend \"s3\" {}\n}\n",
		"twice/b.tf":            "terraform {\n  backend \"gcs\" {}\n}\n",
	}
	for dir, want := range map[string]string{"env": "s3", "env/": "s3", "other": "", "cloudy": "cloud"} {
		got, err := FindBackend(files, dir)
		if err != nil || got.Type != want {
			t.Errorf("%s: got %+v %v, want %q", dir, got, err, want)
		}
	}
	if _, err := FindBackend(files, "twice"); err == nil {
		t.Error("two backends in one module must be an error")
	}
}

func TestFindBackendOverrideAndEmpty(t *testing.T) {
	files := map[string]string{
		"env/backend.tf":          "terraform {\n  backend \"s3\" {\n    bucket = \"b\"\n  }\n}\n",
		"env/backend_override.tf": "terraform {\n  backend \"gcs\" {}\n}\n",
		"plain/backend.tf":        "terraform {\n  backend \"s3\" {}\n}\n",
		"set/backend.tf":          "terraform {\n  backend \"s3\" {\n    bucket = \"b\"\n  }\n}\n",
		"bad/main.tf":             "terraform {\n  backend \"s3\" {\n",
	}
	got, err := FindBackend(files, "env")
	if err != nil || got.Type != "gcs" || got.File != "env/backend_override.tf" || !got.Empty {
		t.Fatalf("an override file must replace the backend: %+v %v", got, err)
	}
	if got, _ := FindBackend(files, "plain"); !got.Empty {
		t.Errorf("backend \"s3\" {} must be empty: %+v", got)
	}
	if got, _ := FindBackend(files, "set"); got.Empty {
		t.Errorf("a backend with settings isn't empty: %+v", got)
	}
	if _, err := FindBackend(files, "bad"); err == nil {
		t.Error("invalid HCL must be an error (fail closed)")
	}
}
