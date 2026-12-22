package api

import (
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
)

func TestStateLocation(t *testing.T) {
	type cfg = map[string]any
	for _, c := range []struct {
		b     iac.Backend
		want  string
		exact bool
	}{
		{iac.Backend{Type: "s3", Config: cfg{"bucket": "b", "key": "k", "region": "r", "secret_key": "hush", "workspace_key_prefix": nil}}, "s3 bucket=b key=k", true},
		{iac.Backend{Type: "http", Config: cfg{"address": "https://me:hush@host/state?token=hush"}}, "http address=https://host/state", true},
		{iac.Backend{Type: "remote", Config: cfg{"organization": "acme", "token": "hush", "workspaces": cfg{"name": "vpc"}}}, `remote organization=acme workspaces={"name":"vpc"}`, true},
		{iac.Backend{Type: "pg", Config: cfg{"conn_str": "postgres://me:hush@host/db"}}, "pg", false},
		{iac.Backend{Type: "http", Config: cfg{"address": nil}}, "http", false},
		{iac.Backend{Type: "local", LocalPath: "vpc/terraform.tfstate"}, "local acme/infra/vpc/terraform.tfstate", true},
		{iac.Backend{Type: "local", LocalPath: "/srv/x.tfstate"}, "local /srv/x.tfstate", true},
		{iac.Backend{Type: "local", LocalPath: "vpc/.terragrunt-cache/h1/h2/terraform.tfstate"}, "local acme/infra/vpc/.terragrunt-cache/terraform.tfstate", true},
	} {
		if got, exact := stateLocation(&c.b, "acme/infra"); got != c.want || exact != c.exact {
			t.Errorf("%+v: got %q %v, want %q %v", c.b, got, exact, c.want, c.exact)
		}
	}
}

func TestSameState(t *testing.T) {
	for _, c := range []struct {
		last, now string
		want      bool
	}{
		{"s3 bucket=b key=k", "s3 bucket=b key=k", true},
		{"s3 bucket=b key=k", "s3 bucket=b key=other", false},
		{"code:s3", "s3 bucket=b key=k", true}, // recorded by an older version
		{"code:gcs", "s3 bucket=b key=k", false},
		{"local", "local acme/infra/vpc/terraform.tfstate", true},
		{"local", "s3 bucket=b key=k", false},
	} {
		if got := sameState(c.last, c.now); got != c.want {
			t.Errorf("%q -> %q: %v", c.last, c.now, got)
		}
	}
}
