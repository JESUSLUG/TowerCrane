package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

// Where an Application instance keeps its state is up to the code (its
// backend block, or Terragrunt's remote_state). TowerCrane doesn't configure
// it: it reads where it is after init and refuses, before planning or
// changing anything:
//   - a state another instance of the project uses: each would plan to
//     destroy or change what the other created;
//   - a state that moved since the last apply: it would start from an empty
//     one and plan to create everything again;
//   - a local state committed to git, unless the project lets TowerCrane
//     commit it (see localstate.go): updating the clone brings back the one
//     in git, older than what TowerCrane applied.

// identityKeys are the backend settings that say *where* the state is (as
// opposed to how to reach it: region, locking, credentials...). The first
// one is always set. Only these are recorded: the rest may hold credentials.
var identityKeys = map[string][]string{
	"s3":         {"bucket", "key", "workspace_key_prefix"},
	"gcs":        {"bucket", "prefix"},
	"azurerm":    {"storage_account_name", "container_name", "key"},
	"oss":        {"bucket", "prefix", "key"},
	"cos":        {"bucket", "prefix", "key"},
	"consul":     {"path", "address"},
	"http":       {"address"},
	"kubernetes": {"secret_suffix", "namespace"},
	"remote":     {"organization", "hostname", "workspaces"},
	"cloud":      {"organization", "hostname", "workspaces"},
}

// stateLocation identifies where a state is, e.g.
// "s3 bucket=acme key=prod/vpc/terraform.tfstate". exact is false when
// TowerCrane can't tell (only the backend's type is known).
func stateLocation(b *iac.Backend, codeRepo string) (location string, exact bool) {
	if b.Type == "local" {
		if path.IsAbs(b.LocalPath) {
			return "local " + b.LocalPath, true
		}
		return "local " + codeRepo + "/" + withoutCacheHash(b.LocalPath), true
	}
	keys := append([]string(nil), identityKeys[b.Type]...)
	if len(keys) == 0 || settingText(b.Config[keys[0]]) == "" {
		return b.Type, false
	}
	sort.Strings(keys)
	parts := []string{b.Type}
	for _, k := range keys {
		if v := settingText(b.Config[k]); v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	return strings.Join(parts, " "), true
}

// settingText renders a backend setting, without the credentials a URL may
// carry.
func settingText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		if u, err := url.Parse(t); err == nil && u.Host != "" {
			u.User, u.RawQuery, u.Fragment = nil, "", ""
			return u.String()
		}
		return t
	}
	out, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(out)
}

// withoutCacheHash drops the two directories Terragrunt names after the
// module's source and version: the state is still the unit's.
func withoutCacheHash(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if part == ".terragrunt-cache" && len(parts) > i+3 {
			return strings.Join(append(parts[:i+1:i+1], parts[i+3:]...), "/")
		}
	}
	return p
}

// sameState compares the location recorded by the last apply with the
// current one. Older versions only recorded "local" or "code:<backend>" for
// a state set in the code: any place in that backend matches.
func sameState(last, now string) bool {
	typ, _, _ := strings.Cut(now, " ")
	return last == now || last == typ || last == "code:"+typ
}

// checkState runs init, reads where the operation's state is, checks it and
// records it on the operation. Every failure is an error: callers fail
// closed.
func (oh *OperationHandler) checkState(op *db.Operation, ws *appWorkspace, executor *iac.Executor, live *liveLog) error {
	backend, err := executor.Init()
	if err != nil {
		return err
	}
	name := ws.App.Metadata.Name
	location, exact := stateLocation(backend, ws.Code.FullName)

	if backend.Type == "local" {
		if !path.IsAbs(backend.LocalPath) {
			tracked, err := git.IsTracked(ws.CodePath, backend.LocalPath)
			if err != nil {
				return fmt.Errorf("failed to check whether the state is in git: %w", err)
			}
			if !strings.Contains(backend.LocalPath, ".terragrunt-cache/") {
				ws.LocalState = backend.LocalPath
			}
			if tracked && ws.CommitState {
				inGit, err := git.FileAt(ws.CodePath, "HEAD", backend.LocalPath)
				if err != nil {
					return fmt.Errorf("failed to read the state in git: %w", err)
				}
				ws.StateInGit = hashOf(inGit)
				if err := checkCommittedState(op, ws, backend.LocalPath, live); err != nil {
					return err
				}
			} else if tracked {
				return fmt.Errorf("Blocked: the state of %s is committed to git (%s in %s). The next update of the repository would replace "+
					"what TowerCrane applied with the older state in git. Let TowerCrane commit it (commitLocalState: true in the project's manifest), "+
					"or use a remote backend: declare it in the code, run `tofu init -migrate-state` once and remove the file from git", name, backend.LocalPath, ws.Code.FullName)
			}
		}
		if ws.CommitState && ws.LocalState != "" {
			live.WriteLine("Local state: " + ws.LocalState + ", committed to " + ws.Code.FullName + " after each apply")
		} else {
			live.WriteLine("WARNING: the state of " + name + " is local: a file on the TowerCrane server, not shared or backed up. " +
				"Declare a remote backend in the code")
		}
	}

	if exact {
		if err := oh.checkStateNotUsed(op, ws, location); err != nil {
			return err
		}
	} else {
		live.WriteLine("TowerCrane can't tell where the " + backend.Type + " backend keeps the state, so it doesn't check whether another Application uses it")
	}

	if !op.Emergency {
		last, err := oh.operationStore.GetLastApplyOrDestroy(op.RepositoryID, name)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fmt.Errorf("failed to read the last apply: %w", err)
		case last.Type == "apply" && last.StateLocation != "" && !sameState(last.StateLocation, location):
			return fmt.Errorf("Blocked: the state of %s moved since its last apply (was %q, now %q). "+
				"With the new location it would start from an empty state and plan to create everything again. "+
				"Move the state first (tofu init -migrate-state), then an admin runs an emergency apply to accept the new location, "+
				"or revert the change", name, last.StateLocation, location)
		}
	}
	op.StateLocation = location
	if err := oh.operationStore.SetStateLocation(op.ID, location); err != nil {
		return fmt.Errorf("failed to record where the state is: %w", err)
	}
	return nil
}

// checkStateNotUsed refuses a state another instance of the project already
// applied to. Instances whose manifest is gone don't count: an Application
// may be renamed and keep its state.
func (oh *OperationHandler) checkStateNotUsed(op *db.Operation, ws *appWorkspace, location string) error {
	used, err := oh.operationStore.ListStateLocations(op.RepositoryID)
	if err != nil {
		return fmt.Errorf("failed to read the states in use: %w", err)
	}
	for _, other := range manifest.LoadIn(ws.Files, oh.projects.Layout(op.RepositoryID)).Apps {
		if other.Metadata.Name == ws.App.Metadata.Name || used[other.Metadata.Name] != location {
			continue
		}
		return fmt.Errorf("Blocked: %s would use the state of %s (%s), and each would undo what the other applied. "+
			"Give each its own in the code: if they run the same code in several groups, use var.%s in the backend "+
			"(with Terragrunt, get_env(\"TOWERCRANE_GROUP\") in remote_state)",
			ws.App.Metadata.Name, other.Metadata.Name, location, manifest.GroupVariable)
	}
	return nil
}
