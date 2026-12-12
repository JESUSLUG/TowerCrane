package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

// Pruning (GitOps): an Application whose manifest was removed from the
// default branch is destroyed, because what is merged is what should exist.
// The removed manifest can't say anything any more, so its LAST APPLIED
// version decides, exactly as for any other plan: its syncPolicy (rules and
// apply) is matched against the destroy plan. With apply: auto and no rule
// about delete, it is destroyed right away; a rule like
//
//	- when: {actions: [delete]}
//	  apply: manual   # or reject
//
// declared before the removal makes it wait for a "yes" (or keeps it, with
// its resources left in the cloud).
//
// TowerCrane never destroys when it can't be sure the Application is gone:
// a manifest of the new commit is invalid (the Application may be in it),
// the commit declares no Application at all, or another Application of the
// same group still uses the same code (a rename: destroying would remove
// what the new one manages).

// pruneItem is a removed Application that a rollout destroys.
type pruneItem struct {
	Name string
	// DependsOn: removed Applications that depended on this one are
	// destroyed first (the reverse of the apply order).
	DependsOn []string
	// SourceSHA: the code commit it was last applied with.
	SourceSHA string
	// Status/Message preset an item that won't be planned (e.g. its last
	// destroy plan was already rejected).
	Status, Message string
}

// pruneBlocker says why a removed Application must not be destroyed, or "".
// head is the new commit's manifests.
func pruneBlocker(head manifest.LoadResult, old *manifest.Application, configRepo string) string {
	if head.ByName(old.Metadata.Name) != nil {
		return "it is in the manifests again"
	}
	if len(head.Errors) > 0 {
		return fmt.Sprintf("some manifests of the new commit are invalid (%v), so it may still be declared", head.Errors[0])
	}
	if len(head.Apps) == 0 {
		// Like Argo CD's allowEmpty: false. No Application at all is far
		// more likely a moved manifests folder than a decision.
		return "the new commit declares no Application at all"
	}
	// Instances of different groups have their own state (the group's
	// spec.state or TOWERCRANE_GROUP), so sharing code is fine there.
	oldRepo := old.CodeRepo(configRepo)
	for _, a := range head.Apps {
		sameState := a.Group == old.Group || a.Group == "" || old.Group == ""
		if sameState && sameRepo(a.CodeRepo(configRepo), oldRepo) && a.Spec.Source.Path == old.Spec.Source.Path {
			return fmt.Sprintf("%s uses the same code (%s: %s); destroying would remove what it manages", a.Metadata.Name, oldRepo, old.Spec.Source.Path)
		}
	}
	return ""
}

// removedApps finds the Applications a rollout must destroy: applied (their
// latest successful apply/destroy is an apply) and no longer in head.
func (h *WebhookHandler) removedApps(ctx context.Context, project *models.Repository, head manifest.LoadResult, layout manifest.Layout) []pruneItem {
	deployed, err := h.ops.operationStore.ListDeployed(project.ID)
	if err != nil {
		log.Printf("rollout: %s: prune: %v", project.FullName, err)
		return nil
	}
	oldFiles := map[string]map[string]string{} // per manifests commit
	removed := map[string]*manifest.Application{}
	lastApply := map[string]*db.Operation{}
	for _, op := range deployed {
		if head.ByName(op.Application) != nil {
			continue
		}
		files, ok := oldFiles[op.CommitSHA]
		if !ok {
			client, err := h.gh.Client(ctx, project)
			if err == nil {
				files, err = client.GetAllTerraformFiles(ctx, project.Owner, project.Name, op.CommitSHA)
			}
			if err != nil {
				log.Printf("rollout: %s: prune: can't read %s: %v", project.FullName, short(op.CommitSHA), err)
				continue
			}
			oldFiles[op.CommitSHA] = files
		}
		old := manifest.LoadIn(files, layout).ByName(op.Application)
		if old == nil {
			continue // applied before it had a manifest of its own name (e.g. before groups)
		}
		if why := pruneBlocker(head, old, project.FullName); why != "" {
			log.Printf("rollout: %s: %s was removed but is not destroyed: %s", project.FullName, op.Application, why)
			continue
		}
		removed[op.Application], lastApply[op.Application] = old, op
	}

	names := make([]string, 0, len(removed))
	for n := range removed {
		names = append(names, n)
	}
	sort.Strings(names)
	items := make([]pruneItem, 0, len(names))
	for _, n := range names {
		it := pruneItem{Name: n, SourceSHA: lastApply[n].SourceCommitSHA}
		for _, other := range names {
			for _, d := range removed[other].Deps() {
				if d == n {
					it.DependsOn = append(it.DependsOn, other)
				}
			}
		}
		// Its last destroy plan, at the same applied commit, was rejected by
		// its manifest: planning again would say the same.
		if latest, err := h.ops.operationStore.GetLatestByApplication(project.ID, n); err == nil &&
			latest.Prune && latest.Type == "plan" && latest.CommitSHA == lastApply[n].CommitSHA &&
			strings.HasPrefix(latest.PolicyNote, "Rejected") {
			it.Status = db.ItemRejected
			it.Message = "Kept: its last applied manifest rejects destroying it, so its resources stay in the cloud (retry to plan again)"
		}
		items = append(items, it)
	}
	return items
}

// recordEmptyDestroy records that a removed Application has nothing left
// (its destroy plan was empty), so later rollouts don't destroy it again.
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
	oh.operationStore.UpdateSourceCommit(op.ID, plan.SourceCommitSHA)
	oh.operationStore.Complete(op.ID, "success", op.Log, "")
}

// openPruneWorkspace is openWorkspace for a removed Application: the
// manifests and the code at its last apply. It refuses if the Application
// can't be considered removed at the current commit (see pruneBlocker).
func (oh *OperationHandler) openPruneWorkspace(op *db.Operation, project *models.Repository, application string) (*appWorkspace, error) {
	last, err := oh.operationStore.GetLastApplyOrDestroy(project.ID, application)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && last.Type != "apply"):
		return nil, fmt.Errorf("nothing to destroy: %s is not applied", application)
	case err != nil:
		return nil, err
	}

	unlockConfig := git.LockWorkspace(project.FullName)
	configPath, err := oh.prepareWorkspace(op, project)
	if err != nil {
		unlockConfig()
		return nil, err
	}
	layout := oh.projects.Layout(project.ID)
	headFiles, err := readRepoFiles(configPath, op.CommitSHA)
	if err != nil {
		unlockConfig()
		return nil, err
	}
	if !git.CommitExists(configPath, last.CommitSHA) {
		unlockConfig()
		return nil, fmt.Errorf("the manifests' commit of its last apply (%s) is no longer in the repository history", short(last.CommitSHA))
	}
	configFiles, err := readRepoFiles(configPath, last.CommitSHA)
	if err != nil {
		unlockConfig()
		return nil, err
	}
	app, err := resolveApp(configFiles, application, layout)
	if err != nil {
		unlockConfig()
		return nil, err
	}
	if why := pruneBlocker(manifest.LoadIn(headFiles, layout), app, project.FullName); why != "" {
		unlockConfig()
		return nil, fmt.Errorf("not destroying %s: %s", application, why)
	}
	code, err := oh.codeRepo(project, app)
	if err != nil {
		unlockConfig()
		return nil, err
	}

	// The operation runs with what was last applied.
	op.CommitSHA = last.CommitSHA
	oh.operationStore.UpdateCommit(op.ID, op.CommitSHA)
	codeSHA := last.SourceCommitSHA
	op.SourceCommitSHA = codeSHA
	oh.operationStore.UpdateSourceCommit(op.ID, codeSHA)

	if code.ID == project.ID {
		if err := git.CheckoutCommit(configPath, codeSHA); err != nil {
			unlockConfig()
			return nil, err
		}
		return &appWorkspace{App: app, ConfigSHA: op.CommitSHA, Code: project, CodePath: configPath,
			CodeSHA: codeSHA, Files: configFiles, Prune: true, unlock: unlockConfig}, nil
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
	if err := git.CheckoutCommit(codePath, codeSHA); err != nil {
		unlockCode()
		return nil, fmt.Errorf("%s: %w", code.FullName, err)
	}
	codeFiles, err := readRepoFiles(codePath, codeSHA)
	if err != nil {
		unlockCode()
		return nil, err
	}
	return &appWorkspace{App: app, ConfigSHA: op.CommitSHA, Code: code, CodePath: codePath, CodeSHA: codeSHA,
		Files: mergeProjectFiles(configFiles, codeFiles, layout), Prune: true, unlock: unlockCode}, nil
}
