package api

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/tfmap"
)

// Where an Application instance keeps its Terraform/OpenTofu state.
//
// TowerCrane doesn't store state. The code declares a backend and the
// manifest says where in it (spec.state, on the Group or the Application):
// TowerCrane passes those settings to `init` as -backend-config. Terragrunt
// units keep using their own remote_state.
//
// Before running anything, TowerCrane refuses what would mix states up:
//   - spec.state without a matching backend block in the code;
//   - several instances running the same directory (one Application in
//     several groups) on local state, or on a backend fixed in the code:
//     they would share one state, unless each says spec.state.shared: true
//     (sharing is then the user's decision, written in the manifests);
//   - an instance whose state moved since its last apply: it would start
//     from an empty state and plan to create everything again.
//
// Two instances resolving to the same spec.state (without shared: true on
// both) are refused earlier, when the manifests are loaded
// (manifest.checkStates).

// stateLocal and stateCode prefix the locations recorded for instances
// without spec.state.
const (
	stateLocal = "local"
	stateCode  = "code:"
)

// stateSetup is what an operation needs to reach its state.
type stateSetup struct {
	// BackendConfig: -backend-config values for init.
	BackendConfig []string
	// Location identifies the state ("" for Terragrunt: its remote_state).
	Location string
	// Notes are shown in the operation log (local state, shared state).
	Notes []string
}

// prepareState resolves and checks an operation's state, and records its
// location on the operation. Every failure is an error: callers fail
// closed.
func (oh *OperationHandler) prepareState(op *db.Operation, ws *appWorkspace) (*stateSetup, error) {
	// {project}: the project's name. A repository connected without a
	// project (no row in projects) still runs operations: its own name.
	var projectName, configRepo string
	project, err := oh.projects.Get(op.RepositoryID)
	switch {
	case err == nil:
		projectName, configRepo = project.Name, project.Config.FullName
	case errors.Is(err, sql.ErrNoRows):
		repo, err := oh.repositoryStore.GetRepositoryByID(op.RepositoryID)
		if err != nil {
			return nil, fmt.Errorf("failed to load the repository: %w", err)
		}
		projectName, configRepo = repo.Name, repo.FullName
	default:
		return nil, fmt.Errorf("failed to load the project: %w", err)
	}
	all := manifest.LoadIn(ws.Files, oh.projects.Layout(op.RepositoryID))
	setup, err := resolveState(ws.App, all, ws.Files, projectName, configRepo, isTerragrunt(ws.Files, ws.App))
	if err != nil {
		return nil, err
	}

	if !op.Emergency && setup.Location != "" {
		last, err := oh.operationStore.GetLastApplyOrDestroy(op.RepositoryID, ws.App.Metadata.Name)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return nil, fmt.Errorf("failed to read the last apply: %w", err)
		case last.Type == "apply" && last.StateLocation != "" && last.StateLocation != setup.Location:
			return nil, fmt.Errorf("Blocked: the state of %s moved since its last apply (was %q, now %q). "+
				"With the new location it would start from an empty state and plan to create everything again. "+
				"Move the state first (tofu init -migrate-state), then an admin runs an emergency apply to accept the new location, "+
				"or revert the change to spec.state.", ws.App.Metadata.Name, last.StateLocation, setup.Location)
		}
	}
	if setup.Location != "" {
		op.StateLocation = setup.Location
		oh.operationStore.SetStateLocation(op.ID, setup.Location)
	}
	return setup, nil
}

// resolveState decides where app keeps its state. all are every instance
// of the project at the same commit, files the code (and manifests).
func resolveState(app *manifest.Application, all manifest.LoadResult, files map[string]string,
	projectName, configRepo string, terragrunt bool) (*stateSetup, error) {
	if terragrunt {
		if !app.State.FromCode() {
			return nil, fmt.Errorf("%s is a Terragrunt unit: its state is set by remote_state in its Terragrunt config. "+
				"Remove spec.state from %s (or from its Group)", app.Spec.Source.Path, app.Metadata.Name)
		}
		return &stateSetup{}, nil
	}

	backend, err := tfmap.FindBackend(files, app.Spec.Source.Path)
	if err != nil {
		return nil, err
	}

	if !app.State.FromCode() {
		switch backend.Type {
		case app.State.Backend:
		case "":
			return nil, fmt.Errorf("spec.state of %s uses the %s backend, but %s declares no backend. "+
				"Add `terraform { backend %q {} }` to it: TowerCrane fills in the settings",
				app.Metadata.Name, app.State.Backend, app.Spec.Source.Path, app.State.Backend)
		default:
			return nil, fmt.Errorf("spec.state of %s uses the %s backend, but %s declares %q",
				app.Metadata.Name, app.State.Backend, backend.File, backend.Type)
		}
		resolved := app.State.Resolve(app.StateVarsFor(projectName, configRepo))
		setup := &stateSetup{
			BackendConfig: manifest.BackendConfig(resolved),
			Location:      app.State.Location(resolved),
		}
		if others := all.SharesStateWith(app); len(others) > 0 {
			setup.Notes = append(setup.Notes, sharedNote(others))
		}
		return setup, nil
	}

	// No backend in spec.state: the state is wherever the code says, the
	// same for every instance that runs this directory.
	if backend.Type != "" && backend.Empty {
		return nil, fmt.Errorf("%s declares an empty %s backend (TowerCrane fills it in from spec.state), but %s has no spec.state. "+
			"Set spec.state on its Group (or on the Application)", backend.File, backend.Type, app.Metadata.Name)
	}
	setup := &stateSetup{Location: stateCode + backend.Type}
	if backend.Type == "" {
		setup.Location = stateLocal
		setup.Notes = append(setup.Notes, "WARNING: "+app.Spec.Source.Path+" declares no backend, so its state is local: a file in "+
			"TowerCrane's clone of the repository, not backed up. Declare a backend and set spec.state.")
	}
	others := sameDirInstances(app, all.Apps, configRepo)
	if len(others) == 0 {
		return setup, nil
	}
	var notShared []string
	for _, o := range append([]*manifest.Application{app}, others...) {
		if !o.State.IsShared() {
			notShared = append(notShared, o.Metadata.Name)
		}
	}
	if len(notShared) == 0 {
		setup.Notes = append(setup.Notes, sharedNote(instanceNames(others)))
		return setup, nil
	}
	names := strings.Join(append([]string{app.Metadata.Name}, instanceNames(others)...), ", ")
	where := "local state: they would share one terraform.tfstate"
	if backend.Type != "" {
		where = fmt.Sprintf("the %s backend fixed in %s: they would share one state", backend.Type, backend.File)
	}
	return nil, fmt.Errorf("Blocked: %s run %s on %s. "+
		"To give each its own, declare an empty backend in the code (`terraform { backend \"s3\" {} }`) and set spec.state in their Groups. "+
		"If sharing it is intended, set `state: {shared: true}` on each of them (missing on %s)",
		names, app.Spec.Source.Path, where, strings.Join(notShared, ", "))
}

func sharedNote(others []string) string {
	return "State shared on purpose (spec.state.shared) with " + strings.Join(others, ", ")
}

// sameDirInstances are the other instances that run the same directory of
// the same code repository as app and keep their state where the code says
// (no backend in spec.state).
func sameDirInstances(app *manifest.Application, all []*manifest.Application, configRepo string) []*manifest.Application {
	var out []*manifest.Application
	for _, o := range all {
		if o.Metadata.Name == app.Metadata.Name || !o.State.FromCode() {
			continue
		}
		if sameRepo(o.CodeRepo(configRepo), app.CodeRepo(configRepo)) && o.Spec.Source.Path == app.Spec.Source.Path {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Metadata.Name < out[j].Metadata.Name })
	return out
}

func instanceNames(apps []*manifest.Application) []string {
	out := make([]string, len(apps))
	for i, a := range apps {
		out[i] = a.Metadata.Name
	}
	return out
}
