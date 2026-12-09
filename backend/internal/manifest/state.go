package manifest

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// State says where an instance keeps its Terraform/OpenTofu state: a
// backend the code declares (e.g. an empty `backend "s3" {}`) and the
// values TowerCrane fills in at `init` (-backend-config). A Group sets it
// for its instances; an Application's own spec.state wins over its group's.
//
//	state:
//	  backend: s3
//	  config:
//	    bucket: acme-tfstate-prod
//	    region: us-east-1
//	    key: "{project}/{group}/{app}/terraform.tfstate"   # the s3 default
//
// Config values may use placeholders, replaced per instance: {project},
// {repo} (the code repository, owner/name), {group}, {app} and {instance}.
//
// Two instances never share a state by accident: TowerCrane refuses it
// unless every one of them says shared: true. `state: {shared: true}`
// without a backend keeps the state where the code says (or the group's
// spec.state, for an Application) and only allows sharing it.
type State struct {
	Backend string         `yaml:"backend" json:"backend,omitempty"`
	Config  map[string]any `yaml:"config" json:"config,omitempty"`
	// Shared: several instances use this state on purpose.
	Shared bool `yaml:"shared" json:"shared,omitempty"`
}

// FromCode reports a state TowerCrane doesn't set: the code's backend
// (only shared: true was given, or nothing at all).
func (s *State) FromCode() bool { return s == nil || s.Backend == "" }

// IsShared reports whether the state may be shared with other instances.
func (s *State) IsShared() bool { return s != nil && s.Shared }

// effectiveState merges an Application's spec.state over its group's: a
// state with a backend replaces the group's; `{shared: true}` alone keeps
// the group's backend and marks it shared.
func effectiveState(app, group *State) *State {
	switch {
	case app == nil:
		return group
	case app.Backend != "" || group == nil:
		return app
	}
	merged := *group
	merged.Shared = merged.Shared || app.Shared
	return &merged
}

// StateVars are the placeholder values of one instance.
type StateVars struct {
	Project, Repo, Group, App, Instance string
}

var (
	backendRe     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	configKeyRe   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	placeholderRe = regexp.MustCompile(`\{[^{}]*\}`)
	// Backend settings that carry credentials (s3, azurerm, gcs...).
	// Names *about* credentials (skip_credentials_validation,
	// oidc_token_file_path) are fine.
	secretKeyRe  = regexp.MustCompile(`(^|_)(secret|password)(_|$)|(^|_)token$|^(access_key|sse_customer_key|encryption_key|credentials)$`)
	placeholders = map[string]bool{"{project}": true, "{repo}": true, "{group}": true, "{app}": true, "{instance}": true}
)

// defaultKeys are the config entries TowerCrane fills in when the manifest
// leaves them out, per backend.
var defaultKeys = map[string]map[string]string{
	"s3": {"key": "{project}/{group}/{app}/terraform.tfstate"},
}

// identityKeys are the config entries that say *where* the state is (as
// opposed to how to reach it: region, locking...). Two instances with the
// same identity share one state; an instance whose identity changes starts
// from another state. Backends not listed use every entry.
var identityKeys = map[string][]string{
	"s3":      {"bucket", "key", "workspace_key_prefix"},
	"gcs":     {"bucket", "prefix"},
	"azurerm": {"storage_account_name", "container_name", "key"},
}

func (s *State) validate(field string) error {
	if s == nil {
		return nil
	}
	switch {
	case s.Backend == "" && len(s.Config) == 0 && s.Shared:
		return nil // only allows sharing the state the code (or group) sets
	case !backendRe.MatchString(s.Backend):
		return fmt.Errorf("%s.backend is required: the backend type the code declares (e.g. s3)", field)
	case s.Backend == "local":
		return fmt.Errorf("%s.backend can't be local: local state lives on the TowerCrane server and isn't shared or backed up", field)
	}
	for k, v := range s.Config {
		if !configKeyRe.MatchString(k) {
			return fmt.Errorf("%s.config: invalid setting name %q", field, k)
		}
		if secretKeyRe.MatchString(k) {
			return fmt.Errorf("%s.config.%s: credentials don't belong in a manifest (it is in git and in every operation log); the group's cloud account provides them", field, k)
		}
		str, err := scalar(v)
		if err != nil {
			return fmt.Errorf("%s.config.%s: %w", field, k, err)
		}
		for _, p := range placeholderRe.FindAllString(str, -1) {
			if !placeholders[p] {
				return fmt.Errorf("%s.config.%s: unknown placeholder %s (use {project}, {repo}, {group}, {app} or {instance})", field, k, p)
			}
		}
	}
	return nil
}

// scalar renders a config value: strings, numbers and booleans only, the
// values -backend-config=key=value can carry.
func scalar(v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", errors.New("null values are not allowed")
	case string:
		return t, nil
	case bool, int, int64, uint64, float64:
		return fmt.Sprint(t), nil
	}
	return "", errors.New("must be a string, number or boolean")
}

// Resolve returns the backend settings for one instance, sorted by name,
// with placeholders replaced and the backend's defaults filled in.
func (s *State) Resolve(v StateVars) map[string]string {
	if s == nil {
		return nil
	}
	out := map[string]string{}
	for k, d := range defaultKeys[s.Backend] {
		out[k] = d
	}
	for k, val := range s.Config {
		str, _ := scalar(val) // validated
		out[k] = str
	}
	r := strings.NewReplacer("{project}", v.Project, "{repo}", v.Repo, "{group}", v.Group,
		"{app}", v.App, "{instance}", v.Instance)
	for k, val := range out {
		if v.Group == "" { // without groups, drop the {group} path segment
			val = strings.ReplaceAll(strings.ReplaceAll(val, "{group}/", ""), "/{group}", "")
		}
		out[k] = r.Replace(val)
	}
	return out
}

// BackendConfig renders resolved settings as -backend-config arguments'
// values ("key=value"), sorted.
func BackendConfig(resolved map[string]string) []string {
	out := make([]string, 0, len(resolved))
	for k, v := range resolved {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// Location identifies where the state is: the backend and its identity
// settings, e.g. "s3 bucket=acme key=prod/vpc/terraform.tfstate".
func (s *State) Location(resolved map[string]string) string {
	if s == nil {
		return ""
	}
	keys := identityKeys[s.Backend]
	if keys == nil {
		for k := range resolved {
			keys = append(keys, k)
		}
	}
	keys = append([]string(nil), keys...)
	sort.Strings(keys)
	parts := []string{s.Backend}
	for _, k := range keys {
		if v, ok := resolved[k]; ok {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, " ")
}

// StateVarsFor are an instance's placeholder values. project is the
// project's name and configRepo its configuration repository.
func (a *Application) StateVarsFor(project, configRepo string) StateVars {
	return StateVars{Project: project, Repo: a.CodeRepo(configRepo), Group: a.Group, App: a.App, Instance: a.Metadata.Name}
}

// checkStates drops instances whose state would land where another
// instance's does, unless both say shared: true. Placeholders are compared
// per project, so {project} is the same for every instance here. States
// the code sets are checked when an operation runs (the code is needed).
func (r *LoadResult) checkStates() {
	seen := map[string]*Application{}
	var kept []*Application
	for _, a := range r.Apps {
		if a.State.FromCode() {
			kept = append(kept, a)
			continue
		}
		loc := a.State.Location(a.State.Resolve(a.StateVarsFor("{project}", "")))
		if other, dup := seen[loc]; dup && !(a.State.IsShared() && other.State.IsShared()) {
			r.Errors = append(r.Errors, fmt.Errorf("%s: %s would keep its state where %s does (%s): give each instance its own key, "+
				"or set shared: true on both if they share it on purpose", a.File, a.Metadata.Name, other.Metadata.Name, loc))
			continue
		}
		if _, dup := seen[loc]; !dup {
			seen[loc] = a
		}
		kept = append(kept, a)
	}
	r.Apps = kept
}

// SharesStateWith lists the other instances whose spec.state resolves to
// the same location as a's (for the operation log).
func (r LoadResult) SharesStateWith(a *Application) []string {
	if a.State.FromCode() {
		return nil
	}
	loc := func(x *Application) string { return x.State.Location(x.State.Resolve(x.StateVarsFor("{project}", ""))) }
	mine := loc(a)
	var out []string
	for _, o := range r.Apps {
		if o.Metadata.Name != a.Metadata.Name && !o.State.FromCode() && loc(o) == mine {
			out = append(out, o.Metadata.Name)
		}
	}
	sort.Strings(out)
	return out
}
