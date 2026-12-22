package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"path"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

// What is removed from git, and what TowerCrane does about it. The two
// layers mean different things:
//
//   - The manifest says "TowerCrane manages this, with these rules".
//     Removing it means "stop managing it": the Application is ORPHANED.
//     Its resources stay in the cloud and the project's alerts say so
//     (like Argo CD without the resources finalizer, Crossplane's
//     deletionPolicy: Orphan or OpenTofu's removed { destroy = false }).
//
//   - The code says "this infrastructure must exist". Removing resources from
//     it plans their deletes, and the Application's syncPolicy decides as for
//     any change. Removing the whole unit (nothing left in source.path) while
//     the manifest still manages it means "nothing must exist here": the
//     rollout plans a destroy with the code of its last apply (the only code
//     that knows what exists) and the CURRENT manifest's policy (editScope on
//     the deleted files, syncPolicy rules and apply on the destroy plan).

// codeIsGone reports whether nothing is left in an Application's
// source.path: files are its code repository's files at the new commit.
// The repository root never counts as gone.
func codeIsGone(app *manifest.Application, files map[string]string) bool {
	dir := path.Clean(strings.TrimPrefix(app.Spec.Source.Path, "./"))
	if dir == "." || dir == "" || dir == "/" {
		return false
	}
	for p := range files {
		if strings.HasPrefix(p, dir+"/") && !strings.HasSuffix(p, ".yaml") && !strings.HasSuffix(p, ".yml") {
			return false
		}
	}
	return true
}

// pruneItem is how a rollout handles an Application whose code is gone.
type pruneItem struct {
	// Destroy: the item plans a destroy. Otherwise it is preset (Status,
	// Message): already destroyed.
	Destroy bool
	// DependsOn: in a destroy, the other destroyed Applications that
	// depended on it (they go first).
	DependsOn []string
	// SourceSHA: the code commit its destroy uses (its last apply).
	SourceSHA       string
	Status, Message string
}

// pruneDeps is the order removed units are destroyed in: the reverse of the
// apply order among them (what used another one goes first). Dependencies
// on Applications that stay don't hold a destroy back.
func pruneDeps(name string, pruned map[string]*manifest.Application) []string {
	var deps []string
	for other, a := range pruned {
		for _, d := range a.Deps() {
			if d == name {
				deps = append(deps, other)
			}
		}
	}
	return deps
}

// Prune states of an Application whose code is gone.
const (
	pruneDestroy = "destroy" // applied: plan its destroy
	pruneGone    = "gone"    // TowerCrane already destroyed it: nothing to do
)

// pruneState says how a rollout handles an Application whose code is gone,
// from its latest successful apply or destroy. "" (never applied): it is
// planned as usual, so a wrong source.path fails visibly.
func (h *WebhookHandler) pruneState(repoID, name string) (string, *db.Operation) {
	last, err := h.ops.operationStore.GetLastApplyOrDestroy(repoID, name)
	switch {
	case err != nil:
		return "", nil
	case last.Type == "apply":
		return pruneDestroy, last
	default:
		return pruneGone, last
	}
}

// keptAfterRejection: the destroy was already rejected by its policy for
// the same applied code; planning again would say the same.
func (h *WebhookHandler) keptAfterRejection(repoID, name string, lastApply *db.Operation) bool {
	latest, err := h.ops.operationStore.GetLatestByApplication(repoID, name)
	return err == nil && latest.Prune && latest.Type == "plan" && latest.SourceCommitSHA == lastApply.SourceCommitSHA &&
		strings.HasPrefix(latest.PolicyNote, "Rejected")
}

// orphanedApps are the Applications TowerCrane applied (their latest
// successful apply or destroy is an apply) that no manifest declares any
// more: their resources are still in the cloud, unmanaged.
func orphanedApps(ops *db.OperationStore, repoID string, loaded manifest.LoadResult) []string {
	out := []string{}
	deployed, err := ops.ListDeployed(repoID)
	if err != nil {
		log.Printf("orphans: %v", err)
		return out
	}
	for _, op := range deployed {
		if loaded.ByName(op.Application) == nil {
			out = append(out, op.Application)
		}
	}
	return out
}

// recordEmptyDestroy records that an Application whose code is gone has
// nothing left (its destroy plan was empty), so later rollouts don't plan
// its destroy again.
func (oh *OperationHandler) recordEmptyDestroy(plan *db.Operation) {
	op := &db.Operation{
		RepositoryID: plan.RepositoryID,
		UserID:       plan.UserID,
		Type:         "destroy",
		Status:       "running",
		Application:  plan.Application,
		Environment:  plan.Environment,
		WorkingDir:   plan.WorkingDir,
		CommitSHA:    plan.CommitSHA,
		SourcePlanID: plan.ID,
		Prune:        true,
		Log:          "Nothing left to destroy: the destroy plan " + plan.ID + " was empty",
	}
	if err := oh.operationStore.Create(op); err != nil {
		log.Printf("prune: %s: %v", plan.Application, err)
		return
	}
	oh.operationStore.UpdateSourceCommit(op.ID, plan.SourceRepo, plan.SourceCommitSHA)
	oh.operationStore.Complete(op.ID, "success", op.Log, "")
}

// openPruneWorkspace is openWorkspace for an Application whose code is gone:
// the CURRENT manifests, and its code at the commit of its last apply
// (checked out, so the engine sees what exists). HeadCodeSHA keeps the new
// commit, for the editScope check of the deletion. It refuses when the
// Application isn't declared any more or its code is back.
func (oh *OperationHandler) openPruneWorkspace(op *db.Operation, project *models.Repository, application string) (*appWorkspace, error) {
	last, err := oh.operationStore.GetLastApplyOrDestroy(project.ID, application)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && last.Type != "apply"):
		return nil, fmt.Errorf("nothing to destroy: %s is not applied", application)
	case err != nil:
		return nil, err
	}
	oldCode := last.SourceCommitSHA

	unlockConfig := git.LockWorkspace(project.FullName)
	configPath, err := oh.prepareWorkspace(op, project) // the current manifests
	if err != nil {
		unlockConfig()
		return nil, err
	}
	configFiles, err := readRepoFiles(configPath, op.CommitSHA)
	if err != nil {
		unlockConfig()
		return nil, err
	}
	layout := oh.projects.Layout(project.ID)
	app, err := resolveApp(configFiles, application, layout)
	if err != nil {
		unlockConfig()
		return nil, fmt.Errorf("not destroying %s: it is not declared any more (removing a manifest only stops managing it): %w", application, err)
	}
	code, err := oh.codeRepo(project, app)
	if err != nil {
		unlockConfig()
		return nil, err
	}
	op.SourceCommitSHA = oldCode
	oh.operationStore.UpdateSourceCommit(op.ID, code.FullName, oldCode)

	if code.ID == project.ID {
		if !codeIsGone(app, configFiles) {
			unlockConfig()
			return nil, fmt.Errorf("not destroying %s: its code (%s) exists again", application, app.Spec.Source.Path)
		}
		head := op.CommitSHA
		if err := git.CheckoutCommit(configPath, oldCode); err != nil {
			unlockConfig()
			return nil, err
		}
		oldFiles, err := readRepoFiles(configPath, oldCode)
		if err != nil {
			unlockConfig()
			return nil, err
		}
		// The manifests stay the current ones; only the code is the old one.
		return &appWorkspace{App: app, ConfigSHA: op.CommitSHA, Code: project, CodePath: configPath,
			CodeSHA: oldCode, HeadCodeSHA: head, Files: mergeProjectFiles(configFiles, oldFiles, layout),
			Prune: true, unlock: unlockConfig}, nil
	}

	unlockConfig()
	unlockCode := git.LockWorkspace(code.FullName)
	token, err := oh.gh.Token(context.Background(), code)
	if err != nil {
		unlockCode()
		return nil, err
	}
	branch := code.DefaultBranch
	if branch == "" {
		branch = "main"
	}
	codePath, err := git.EnsureWorkspace(code.FullName, code.URL, branch, token)
	if err != nil {
		unlockCode()
		return nil, fmt.Errorf("failed to prepare the workspace of %s: %w", code.FullName, err)
	}
	head, err := git.CurrentCommit(codePath)
	if err != nil {
		unlockCode()
		return nil, err
	}
	headFiles, err := readRepoFiles(codePath, head)
	if err != nil {
		unlockCode()
		return nil, err
	}
	if !codeIsGone(app, headFiles) {
		unlockCode()
		return nil, fmt.Errorf("not destroying %s: its code (%s: %s) exists again", application, code.FullName, app.Spec.Source.Path)
	}
	if err := git.CheckoutCommit(codePath, oldCode); err != nil {
		unlockCode()
		return nil, fmt.Errorf("%s: %w", code.FullName, err)
	}
	oldFiles, err := readRepoFiles(codePath, oldCode)
	if err != nil {
		unlockCode()
		return nil, err
	}
	return &appWorkspace{App: app, ConfigSHA: op.CommitSHA, Code: code, CodePath: codePath, CodeSHA: oldCode,
		HeadCodeSHA: head, Files: mergeProjectFiles(configFiles, oldFiles, layout), Prune: true, unlock: unlockCode}, nil
}
