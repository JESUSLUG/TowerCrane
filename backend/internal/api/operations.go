package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/cloud"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/JESUSLUG/TowerCrane/backend/internal/secrets"
	"github.com/gin-gonic/gin"
)

type OperationHandler struct {
	gh              *GitHubAccess
	integrations    *db.IntegrationStore
	operationStore  *db.OperationStore
	repositoryStore *db.RepositoryStore
	userStore       *db.UserStore

	// runner is where the engines run: a local subprocess or a sandbox
	// container per operation (TOWERCRANE_RUNNER, see iac/runner.go).
	runner iac.Runner

	// onPlanResolved tells the rollout engine that a plan waiting for a
	// "yes" was confirmed (apply = its apply, possibly still running) or
	// discarded (apply = nil).
	onPlanResolved func(planID string, apply *db.Operation)

	// storePlan stores a plan's result through the rollout engine, which may
	// be waiting for an older plan of the same Application.
	storePlan func(plan *db.Operation) error

	// locks are the admins' emergency stops (see locks.go).
	locks *db.LockStore

	// projects resolves an Application's code repository (spec.source.repo).
	projects *db.ProjectStore

	// Live logs of running operations (see livelog.go).
	logsMu sync.Mutex
	logs   map[string]*liveLog
}

type OperationRequest struct {
	RepositoryID string `json:"repository_id" binding:"required"`
	// Application is the manifest's metadata.name.
	Application string `json:"application" binding:"required"`
	// Emergency (admins only) runs the operation without the TowerCrane
	// policy ("break glass").
	Emergency bool `json:"emergency"`
	// Confirm must repeat the Application name for emergency apply/destroy,
	// as a deliberate second step.
	Confirm string `json:"confirm"`
	// Lock also locks the Application, before the apply or destroy starts
	// (admins only, see locks.go).
	Lock bool `json:"lock"`
}

type OperationResponse struct {
	ID           string `json:"id"`
	RepositoryID string `json:"repository_id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	Application  string `json:"application"`
	Environment  string `json:"environment"`
	WorkingDir   string `json:"working_dir"`
	// CommitSHA is the manifests' commit, in ConfigRepo; SourceCommitSHA the
	// code's, in SourceRepo.
	CommitSHA            string `json:"commit_sha,omitempty"`
	ConfigRepo           string `json:"config_repo,omitempty"`
	SourceCommitSHA      string `json:"source_commit_sha,omitempty"`
	SourceRepo           string `json:"source_repo,omitempty"`
	CreatedAt            string `json:"created_at"`
	Log                  string `json:"log,omitempty"`
	Error                string `json:"error,omitempty"`
	Plan                 string `json:"plan,omitempty"`
	Emergency            bool   `json:"emergency"`
	HasChanges           bool   `json:"has_changes"`
	AwaitingConfirmation bool   `json:"awaiting_confirmation"`
	PolicyNote           string `json:"policy_note,omitempty"`
	SourcePlanID         string `json:"source_plan_id,omitempty"`
}

func NewOperationHandler(operationStore *db.OperationStore, repositoryStore *db.RepositoryStore, userStore *db.UserStore,
	integrations *db.IntegrationStore, gh *GitHubAccess) *OperationHandler {
	return &OperationHandler{
		gh:              gh,
		integrations:    integrations,
		operationStore:  operationStore,
		repositoryStore: repositoryStore,
		userStore:       userStore,
	}
}

func toOperationResponse(op *db.Operation) *OperationResponse {
	return &OperationResponse{
		ID:                   op.ID,
		RepositoryID:         op.RepositoryID,
		Type:                 op.Type,
		Status:               op.Status,
		Application:          op.Application,
		Environment:          op.Environment,
		WorkingDir:           op.WorkingDir,
		CommitSHA:            op.CommitSHA,
		ConfigRepo:           op.ConfigRepo,
		SourceCommitSHA:      op.SourceCommitSHA,
		SourceRepo:           op.SourceRepo,
		CreatedAt:            op.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		Log:                  op.Log,
		Error:                op.Error,
		Plan:                 op.Plan,
		Emergency:            op.Emergency,
		HasChanges:           op.HasChanges,
		AwaitingConfirmation: op.AwaitingConfirmation,
		PolicyNote:           op.PolicyNote,
		SourcePlanID:         op.SourcePlanID,
	}
}

func (oh *OperationHandler) ExecutePlan(c *gin.Context)    { oh.createAndRun(c, "plan") }
func (oh *OperationHandler) ExecuteApply(c *gin.Context)   { oh.createAndRun(c, "apply") }
func (oh *OperationHandler) ExecuteDestroy(c *gin.Context) { oh.createAndRun(c, "destroy") }

// roleFor is the role each operation needs on its Application. Applying and
// destroying by hand is for emergencies: changes are applied by saying "yes" to
// their plan, and an Application is destroyed by deleting its code.
func roleFor(opType string) auth.Role {
	if opType == "plan" {
		return auth.RoleMember
	}
	return auth.RoleAdmin
}

// createAndRun validates the request, persists a pending Operation record,
// and kicks off the real `tofu` invocation in the background so the HTTP
// request returns immediately; the frontend polls GetOperation for progress.
func (oh *OperationHandler) createAndRun(c *gin.Context, opType string) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req OperationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	req.Application = strings.TrimSpace(req.Application)
	if req.RepositoryID != c.Param("repo_id") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "repository_id is not the project of the URL"})
		return
	}
	if !canUse(c, roleFor(opType), req.RepositoryID, req.Application, "Application not found") {
		return
	}
	if opType != "plan" && !req.Emergency {
		c.JSON(http.StatusBadRequest, gin.H{"error": "run a plan and say \"yes\" to it; " + opType + " by hand is only for emergencies"})
		return
	}
	if req.Emergency {
		if !accessFrom(c).IsAdmin() {
			c.JSON(http.StatusForbidden, gin.H{"error": "only admins can run emergency operations"})
			return
		}
		if opType != "plan" && strings.TrimSpace(req.Confirm) != req.Application {
			c.JSON(http.StatusBadRequest, gin.H{"error": "to confirm an emergency " + opType + ", type the Application name (" + req.Application + ")"})
			return
		}
	}

	if req.Lock && opType == "plan" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a plan doesn't lock the Application"})
		return
	}

	repo, err := oh.repositoryStore.GetRepositoryByID(req.RepositoryID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "repository not found"})
		return
	}
	if req.Lock {
		// Before the operation starts, and kept even if it fails.
		l := &db.Lock{RepositoryID: repo.ID, Scope: db.LockApplication, Name: req.Application,
			Reason: map[string]string{"destroy": "destroyed on purpose", "apply": "after an emergency apply"}[opType], CreatedBy: actorName(oh.userStore, userID)}
		added, err := oh.locks.Add(l)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to lock it, so nothing was started"})
			return
		}
		if added { // else it was already locked: that lock stays
			log.Printf("locks: %s locked application %q of %s: %s", l.CreatedBy, l.Name, repo.FullName, l.Reason)
		}
	}

	logMsg := fmt.Sprintf("Initializing %s operation...", opType)
	if req.Emergency {
		logMsg = fmt.Sprintf("EMERGENCY %s requested by an admin: the TowerCrane policy is skipped for this operation.", opType)
	}
	operation := &db.Operation{
		RepositoryID: req.RepositoryID,
		UserID:       userID,
		Type:         opType,
		Status:       "pending",
		Application:  req.Application,
		Environment:  req.Application,
		Emergency:    req.Emergency,
		Log:          logMsg,
	}
	if err := oh.operationStore.Create(operation); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create operation"})
		return
	}

	go oh.runWith(operation, repo, runOptions{})

	c.JSON(http.StatusAccepted, toOperationResponse(operation))
}

func (oh *OperationHandler) GetOperation(c *gin.Context) {
	operation, err := oh.operationStore.GetByID(c.Param("operation_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Operation not found"})
		return
	}
	if !canUse(c, auth.RoleReadOnly, operation.RepositoryID, operation.Application, "Operation not found") {
		return
	}
	c.JSON(http.StatusOK, toOperationResponse(operation))
}

// ListOperations returns the latest operations the caller may see.
func (oh *OperationHandler) ListOperations(c *gin.Context) {
	const want, page = 50, 200
	access, repoID := accessFrom(c), c.Param("repo_id")
	responses := make([]*OperationResponse, 0, want)
	for offset := 0; len(responses) < want; offset += page {
		size := page
		if access.CanProject(auth.RoleReadOnly, repoID) {
			size = want // nothing to leave out
		}
		operations, err := oh.operationStore.ListByRepository(repoID, size, offset)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to list operations"})
			return
		}
		for _, op := range operations {
			if len(responses) < want && access.Can(auth.RoleReadOnly, repoID, op.Application) {
				responses = append(responses, toOperationResponse(op))
			}
		}
		if len(operations) < page {
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{"operations": responses})
}

// ConfirmPlan is the "yes": an approver confirms a plan that is waiting for
// confirmation, and TowerCrane applies exactly that saved plan. Emergency
// plans can only be confirmed by admins.
func (oh *OperationHandler) ConfirmPlan(c *gin.Context) {
	plan, err := oh.operationStore.GetByID(c.Param("operation_id"))
	if err != nil || plan.Type != "plan" {
		c.JSON(http.StatusNotFound, gin.H{"error": "plan not found"})
		return
	}
	if !canUse(c, auth.RoleApprover, plan.RepositoryID, plan.Application, "plan not found") {
		return
	}
	if plan.Emergency && !accessFrom(c).IsAdmin() {
		c.JSON(http.StatusForbidden, gin.H{"error": "only admins can confirm an emergency plan"})
		return
	}
	repo, err := oh.repositoryStore.GetRepositoryByID(plan.RepositoryID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "repository not found"})
		return
	}

	if !plan.Emergency {
		if why := oh.lockError(repo.ID, plan.Application); why != "" { // the plan keeps waiting
			c.JSON(http.StatusConflict, gin.H{"error": why})
			return
		}
	}

	claimed, err := oh.operationStore.ClaimConfirmation(plan.ID, "Confirmed: applying this plan")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to confirm the plan"})
		return
	}
	if !claimed {
		c.JSON(http.StatusConflict, gin.H{"error": "this plan is not waiting for confirmation (already confirmed, discarded or superseded)"})
		return
	}

	apply := &db.Operation{
		RepositoryID: plan.RepositoryID,
		UserID:       c.GetString("user_id"),
		Type:         applyTypeOf(plan),
		Status:       "pending",
		Application:  plan.Application,
		Environment:  plan.Environment,
		WorkingDir:   plan.WorkingDir,
		Emergency:    plan.Emergency,
		SourcePlanID: plan.ID,
		Prune:        plan.Prune,
		Log:          "Applying the confirmed plan " + plan.ID,
	}
	if err := oh.operationStore.Create(apply); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create the apply"})
		return
	}
	oh.planResolved(plan.ID, apply)
	go oh.runConfirmedApply(apply, plan, repo)
	c.JSON(http.StatusAccepted, toOperationResponse(apply))
}

// DiscardPlan says "no" to a plan waiting for confirmation.
func (oh *OperationHandler) DiscardPlan(c *gin.Context) {
	plan, err := oh.operationStore.GetByID(c.Param("operation_id"))
	if err != nil || plan.Type != "plan" {
		c.JSON(http.StatusNotFound, gin.H{"error": "plan not found"})
		return
	}
	if !canUse(c, auth.RoleApprover, plan.RepositoryID, plan.Application, "plan not found") {
		return
	}
	if plan.Emergency && !accessFrom(c).IsAdmin() {
		c.JSON(http.StatusForbidden, gin.H{"error": "only admins can discard an emergency plan"})
		return
	}
	claimed, err := oh.operationStore.ClaimConfirmation(plan.ID, "Discarded: not applied")
	if err != nil || !claimed {
		c.JSON(http.StatusConflict, gin.H{"error": "this plan is not waiting for confirmation"})
		return
	}
	removePlanFile(plan.PlanFile)
	oh.planResolved(plan.ID, nil)
	c.Status(http.StatusNoContent)
}

// applyTypeOf is what applying a plan is recorded as: a destroy for the
// destroy plan of a removed Application (so TowerCrane knows its resources
// are gone), an apply otherwise.
func applyTypeOf(plan *db.Operation) string {
	if plan.Prune {
		return "destroy"
	}
	return "apply"
}

func (oh *OperationHandler) planResolved(planID string, apply *db.Operation) {
	if oh.onPlanResolved != nil {
		oh.onPlanResolved(planID, apply)
	}
}

func (oh *OperationHandler) setPlanResult(plan *db.Operation) error {
	if oh.storePlan != nil {
		return oh.storePlan(plan)
	}
	return oh.operationStore.SetPlanResult(plan)
}

// retireOutdated is called right before an operation changes the
// infrastructure, with the workspace lock held.
func (oh *OperationHandler) retireOutdated(op *db.Operation) {
	if err := oh.operationStore.RetireOutdated(op); err != nil {
		log.Printf("operation %s: failed to retire the outdated plans: %v", op.ID, err)
	}
}

// runOptions tweaks how an operation is executed.
type runOptions struct {
	// auto marks operations TowerCrane started on its own after a merge: a
	// plan of an apply: auto Application that passes the policy is applied
	// right away; anything else waits for an approver's "yes".
	auto bool
	// job marks an apply or destroy started by a Job (kind: Job). The merged
	// Job authorizes it: it runs without a "yes", and may destroy its own
	// ephemeral Application (lifecycle: job).
	job bool
}

// fail completes an operation as failed.
func (oh *OperationHandler) fail(op *db.Operation, output, msg string) {
	oh.complete(op, "failed", output, msg)
}

func (oh *OperationHandler) runWith(operation *db.Operation, repo *models.Repository, opts runOptions) {
	oh.operationStore.Start(operation.ID)
	live := oh.liveLogFor(operation)

	// One operation at a time per repository clone (the workspace holds the
	// lock of the clone OpenTofu runs in).
	ws, err := oh.openWorkspace(operation, repo, operation.Application)
	if err != nil {
		oh.fail(operation, "", err.Error())
		return
	}
	defer ws.Close()
	if operation.Prune && operation.Type != "plan" {
		oh.fail(operation, "", "A removed Application is destroyed through a plan")
		return
	}
	if ws.Prune {
		live.WriteLine(fmt.Sprintf("The code of %s (%s) was deleted at %s: planning its destroy with the code of its last apply (%s at %s) and the current manifests (%s)",
			operation.Application, ws.App.Spec.Source.Path, short(ws.HeadCodeSHA), ws.Code.FullName, short(ws.CodeSHA), short(ws.ConfigSHA)))
	} else if ws.Code.ID != repo.ID {
		live.WriteLine(fmt.Sprintf("Code from %s at %s (manifests at %s)", ws.Code.FullName, short(ws.CodeSHA), short(ws.ConfigSHA)))
	}

	// Steps 1-2 of the policy.
	dec, err := oh.evaluateApp(operation.RepositoryID, ws)
	if err != nil {
		oh.fail(operation, "", "Policy check failed: "+err.Error())
		return
	}
	operation.WorkingDir = dec.App.Spec.Source.Path
	operation.Environment = path.Base(operation.WorkingDir)
	oh.operationStore.SetLocation(operation.ID, operation.WorkingDir, operation.Environment)

	env, err := oh.tofuEnv(repo, dec.App, live)
	if err != nil {
		oh.fail(operation, "", err.Error())
		return
	}
	if err := restoreStates(ws); err != nil {
		oh.fail(operation, "", "failed to prepare the local state: "+err.Error())
		return
	}
	executor := iac.NewExecutor(iac.ExecutorConfig{
		RepoPath:    ws.CodePath,
		Environment: operation.Environment,
		WorkingDir:  operation.WorkingDir,
		Env:         env,
		PlanFile:    planFilePath(operation.ID),
		Engine:      dec.App.EngineName(),
		Terragrunt:  isTerragrunt(dec.Files, dec.App),
		Log:         live,
		Runner:      oh.runner,
		ID:          operation.ID,
		DestroyPlan: operation.Prune,
	})
	defer executor.Close()
	if err := executor.CheckBinaries(); err != nil {
		oh.fail(operation, "", err.Error())
		return
	}

	if operation.Type != "plan" {
		if why := oh.lockedNow(operation); why != "" {
			oh.fail(operation, "", why)
			return
		}
	}

	switch operation.Type {
	case "plan":
		if err := oh.checkState(operation, ws, executor, live); err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		result, err := executor.Plan()
		if err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		if result.HasError {
			removePlanFile(planFilePath(operation.ID))
			oh.fail(operation, result.Output, result.Error)
			return
		}
		oh.operationStore.UpdatePlan(operation.ID, result.Output)
		oh.keepState(operation, ws, live) // what an earlier operation couldn't commit
		oh.afterPlan(operation, repo, ws, env, executor, dec, result, opts)

	case "apply":
		// Without a "yes": an admin's emergency, or a Job. Plan, check the
		// plan (outside emergencies), then apply exactly that plan.
		if !operation.Emergency && !dec.Allowed() {
			oh.fail(operation, "", dec.Describe())
			return
		}
		if err := oh.checkState(operation, ws, executor, live); err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		result, err := executor.Plan()
		if err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		if result.HasError {
			removePlanFile(planFilePath(operation.ID))
			oh.fail(operation, result.Output, result.Error)
			return
		}
		oh.operationStore.UpdatePlan(operation.ID, result.Output)
		if !operation.Emergency {
			review, err := reviewPlan(executor, planFilePath(operation.ID), dec)
			if err != nil {
				oh.fail(operation, result.Output, "Plan check failed, refusing to apply: "+err.Error())
				return
			}
			// The merged Job is the "yes": manual is fine, reject (and
			// editScope violations) are not.
			if why := review.blockedReason(); why != "" {
				removePlanFile(planFilePath(operation.ID))
				oh.fail(operation, result.Output, why)
				return
			}
		}
		if why := oh.lockedNow(operation); why != "" { // locked while it planned
			removePlanFile(planFilePath(operation.ID))
			oh.fail(operation, result.Output, why)
			return
		}
		oh.retireOutdated(operation)
		applied, err := executor.ApplyPlan(planFilePath(operation.ID))
		oh.keepState(operation, ws, live)
		removePlanFile(planFilePath(operation.ID))
		if err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		if applied.Error != "" {
			oh.fail(operation, applied.Output, applied.Error)
			return
		}
		oh.complete(operation, "success", applied.Output, "")

	case "destroy":
		if !operation.Emergency && !(opts.job && dec.App.Spec.Lifecycle == manifest.LifecycleJob) {
			oh.fail(operation, "", "Only an admin's emergency destroys an Application by hand. Delete its code to destroy it.")
			return
		}
		if err := oh.checkState(operation, ws, executor, live); err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		if why := oh.lockedNow(operation); why != "" {
			oh.fail(operation, "", why)
			return
		}
		oh.retireOutdated(operation)
		result, err := executor.Destroy()
		oh.keepState(operation, ws, live)
		if err != nil {
			oh.fail(operation, "", err.Error())
			return
		}
		if result.Error != "" {
			oh.fail(operation, result.Output, result.Error)
			return
		}
		oh.complete(operation, "success", result.Output, "")
	}
}

// afterPlan decides what happens to a successful plan: nothing (no
// changes), blocked by the policy, applied right away (apply: auto), or
// waiting for an approver's "yes". Called with the workspace lock held.
func (oh *OperationHandler) afterPlan(plan *db.Operation, repo *models.Repository, ws *appWorkspace, env []string,
	executor *iac.Executor, dec *appDecision, result *iac.PlanResult, opts runOptions) {
	// Its result is stored before it shows as finished, so nobody sees a
	// finished plan without knowing whether it has changes or waits.
	finish := func() {
		if err := oh.setPlanResult(plan); err != nil {
			log.Printf("operation %s: failed to store the plan's result: %v", plan.ID, err)
		}
		oh.complete(plan, "success", result.Output, "")
	}
	plan.HasChanges = result.HasChanges
	plan.PlanFile = planFilePath(plan.ID)

	if !result.HasChanges {
		plan.PolicyNote = "No changes: the infrastructure matches the code"
		removePlanFile(plan.PlanFile)
		plan.PlanFile = ""
		if plan.Prune {
			plan.PolicyNote = "Nothing left to destroy: its state is empty"
			oh.recordEmptyDestroy(plan)
		}
		finish()
		return
	}
	sum, err := fileSHA256(plan.PlanFile)
	if err != nil {
		plan.PolicyNote = "Apply blocked: the saved plan could not be read: " + err.Error()
		finish()
		return
	}
	plan.PlanSHA256 = sum

	if plan.Emergency {
		plan.AwaitingConfirmation = true
		plan.PolicyNote = "Emergency plan: only an admin can confirm it, and it will be applied without the TowerCrane policy"
		finish()
		return
	}

	if !dec.Allowed() {
		plan.PolicyNote = "Apply blocked. " + dec.Describe()
		finish()
		return
	}
	review, err := reviewPlan(executor, plan.PlanFile, dec)
	// Why a change that would be applied automatically needs a "yes" now.
	hold := ""
	if opts.auto {
		if oh.lockError(plan.RepositoryID, plan.Application) != "" {
			hold = "Planned while it was locked: once unlocked, it waits for an approver's yes"
		} else if !plan.Prune {
			if destroyed, err := oh.operationStore.DestroyedSinceApply(plan.RepositoryID, plan.Application); err != nil || destroyed {
				hold = "It was destroyed: creating it again waits for an approver's yes"
			}
		}
	}
	switch {
	case err != nil:
		plan.PolicyNote = "Apply blocked: the plan check failed: " + err.Error()
	case len(review.Violations) > 0:
		plan.PolicyNote = "Apply blocked. " + review.blockedReason()
	case review.Decision.Apply == manifest.ApplyReject:
		plan.PolicyNote = review.blockedReason()
		if plan.Prune {
			plan.PolicyNote += "\n  - its code was deleted, but its syncPolicy rejects destroying it: its resources stay in the cloud"
		}
	case opts.auto && review.Decision.Apply == manifest.ApplyAuto && !dec.Onboarding && hold == "":
		plan.PolicyNote = "syncPolicy says auto for every change in this plan: applying automatically"
		finish()
		apply := &db.Operation{
			RepositoryID: plan.RepositoryID,
			UserID:       plan.UserID,
			Type:         applyTypeOf(plan),
			Status:       "pending",
			Application:  plan.Application,
			Environment:  plan.Environment,
			WorkingDir:   plan.WorkingDir,
			SourcePlanID: plan.ID,
			Prune:        plan.Prune,
			Log:          "Auto-applying plan " + plan.ID + " (syncPolicy.apply: auto)",
		}
		if err := oh.operationStore.Create(apply); err == nil {
			oh.applySavedPlan(apply, plan, ws, env)
		}
		return
	default:
		plan.AwaitingConfirmation = true
		switch {
		case dec.Onboarding:
			plan.PolicyNote = "First apply of this Application: waiting for an approver's yes"
		case review.Decision.Apply == manifest.ApplyManual && plan.Prune:
			plan.PolicyNote = describeWaiting("Its code was deleted: destroying it waits for an approver's yes:", review.Decision)
		case review.Decision.Apply == manifest.ApplyManual:
			plan.PolicyNote = describeWaiting("Waiting for an approver's yes:", review.Decision)
		case hold != "":
			plan.PolicyNote = hold
		default:
			plan.PolicyNote = "Waiting for an approver's yes"
		}
	}
	finish()
}

// runConfirmedApply applies a confirmed plan.
func (oh *OperationHandler) runConfirmedApply(apply, plan *db.Operation, repo *models.Repository) {
	// Whatever happens, report the final apply to the rollout engine (after
	// releasing the workspace, since the rollout may start the next plan).
	defer func() {
		if final, err := oh.operationStore.GetByID(apply.ID); err == nil {
			oh.planResolved(plan.ID, final)
		}
	}()
	oh.operationStore.Start(apply.ID)
	applyLog := oh.liveLogFor(apply)
	ws, err := oh.openWorkspace(apply, repo, apply.Application)
	if err != nil {
		oh.fail(apply, "", err.Error())
		return
	}
	defer ws.Close()
	env, err := oh.tofuEnv(repo, ws.App, applyLog)
	if err != nil {
		oh.fail(apply, "", err.Error())
		return
	}
	oh.applySavedPlan(apply, plan, ws, env)
}

// changedSincePlan says what was merged since a plan that the plan depends on
// ("" when nothing: it is still what would be planned now).
func changedSincePlan(ws *appWorkspace, configDir, configSHA, codeSHA string) string {
	if ws.Prune && codeSHA != ws.CodeSHA {
		return "another version of its code was applied"
	}
	configRepo := "" // the code is in another repository
	if configDir == ws.CodePath {
		configRepo = ws.Code.FullName
	}
	in := appInputs{App: ws.App, Files: ws.Files, Settled: db.Settled{ConfigSHA: configSHA, SourceSHA: codeSHA}, CodeRepo: ws.Code.FullName, CodeHead: ws.CodeSHA}
	why, err := touchesSince(in, configRepo, ws.ConfigSHA, func(repo, a, b string) ([]string, error) {
		dir := configDir
		if repo == ws.Code.FullName {
			dir = ws.CodePath
		}
		files, err := git.ChangedFiles(dir, a, b)
		return withoutState(files), err
	}, func(file, sha string) (string, error) {
		content, err := git.FileAt(configDir, sha, file)
		return string(content), err
	}, false)
	if err != nil {
		return err.Error()
	}
	return why
}

// applySavedPlan applies exactly the plan an approver saw. It refuses if
// something it depends on was merged since the plan was made and (outside emergencies)
// re-checks the whole policy, plan included. Called with the workspace lock
// held.
func (oh *OperationHandler) applySavedPlan(apply, plan *db.Operation, ws *appWorkspace, env []string) {
	oh.operationStore.Start(apply.ID)
	live := oh.liveLogFor(apply)

	oh.operationStore.UpdateCommit(apply.ID, ws.ConfigSHA)
	oh.operationStore.UpdateSourceCommit(apply.ID, ws.Code.FullName, ws.CodeSHA)
	planCode := plan.SourceCommitSHA
	if planCode == "" {
		planCode = plan.CommitSHA
	}
	configDir := ws.CodePath
	if !sameRepo(plan.ConfigRepo, ws.Code.FullName) && plan.ConfigRepo != "" {
		configDir = git.WorkspacePath(plan.ConfigRepo)
	}
	if why := changedSincePlan(ws, configDir, plan.CommitSHA, planCode); why != "" {
		removePlanFile(plan.PlanFile)
		oh.fail(apply, "", fmt.Sprintf("Merged since this plan (%s): %s. Run a new plan and confirm that one.", short(plan.CommitSHA), why))
		return
	}

	app := ws.App
	apply.Emergency = plan.Emergency
	if err := restoreStates(ws); err != nil {
		oh.fail(apply, "", "failed to prepare the local state: "+err.Error())
		return
	}
	executor := iac.NewExecutor(iac.ExecutorConfig{
		RepoPath: ws.CodePath, Environment: apply.Environment, WorkingDir: apply.WorkingDir, Env: env,
		Engine: app.EngineName(), Terragrunt: isTerragrunt(ws.Files, app),
		Log: live, Runner: oh.runner, ID: apply.ID,
	})
	defer executor.Close()
	if err := oh.checkState(apply, ws, executor, live); err != nil {
		removePlanFile(plan.PlanFile)
		oh.fail(apply, "", err.Error())
		return
	}
	if !plan.Emergency {
		dec, err := oh.evaluateApp(plan.RepositoryID, ws)
		if err != nil {
			oh.fail(apply, "", "Policy check failed, refusing to apply: "+err.Error())
			return
		}
		if !dec.Allowed() {
			oh.fail(apply, "", dec.Describe())
			return
		}
		review, err := reviewPlan(executor, plan.PlanFile, dec)
		if err != nil {
			oh.fail(apply, "", "Plan check failed, refusing to apply: "+err.Error())
			return
		}
		// Confirming is a "yes": manual is fine; reject never is.
		if why := review.blockedReason(); why != "" {
			oh.fail(apply, "", why)
			return
		}
	}

	// The plan file is checked last, right before applying it: it must be
	// exactly the plan that was reviewed.
	if err := verifyPlanFile(plan); err != nil {
		removePlanFile(plan.PlanFile)
		oh.fail(apply, "", err.Error())
		return
	}
	if why := oh.lockedNow(apply); why != "" { // locked since the "yes"
		removePlanFile(plan.PlanFile)
		oh.fail(apply, "", why)
		return
	}
	oh.retireOutdated(apply)
	result, err := executor.ApplyPlan(plan.PlanFile)
	oh.keepState(apply, ws, live)
	if err != nil {
		oh.fail(apply, "", err.Error())
		return
	}
	removePlanFile(plan.PlanFile)
	if result.Error != "" {
		oh.fail(apply, result.Output, result.Error)
		return
	}
	oh.complete(apply, "success", result.Output, "")
}

// cloudAccountFor resolves the cloud account an instance runs with (see
// cloudaccess.go): its Group's or spec.destination.cloudAccount, an admin's
// emergency override, or the project's only usable account when it names
// none. The override, if any, is returned so the operation's log shows it.
func (oh *OperationHandler) cloudAccountFor(repo *models.Repository, app *manifest.Application) (*db.CloudAccount, *db.CloudAccountOverride, error) {
	ca, err := newCloudAccess(repo, oh.integrations, oh.projects)
	if err != nil {
		return nil, nil, err
	}
	where := "spec.destination.cloudAccount"
	if app.Group != "" {
		where = fmt.Sprintf("Group %q in %s", app.Group, app.GroupFile)
	}
	st := ca.resolve(app.Group, app.CloudAccount, where)
	switch {
	case st.Account != nil:
		return st.Account, st.Override, nil
	case st.Problem != "":
		return nil, nil, errors.New(st.Problem)
	}
	return ca.fallback(), nil, nil // nil: no cloud credentials (e.g. modules without providers)
}

// planFilePath is where an operation's saved plan lives: outside the
// repository clone (which is reset before every operation), readable only
// by TowerCrane since plans can contain variable values.
func planFilePath(operationID string) string {
	dir := filepath.Join(git.WorkspaceRoot(), "plans")
	_ = os.MkdirAll(dir, 0o700)
	return filepath.Join(dir, operationID+".tfplan")
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// verifyPlanFile refuses a saved plan that changed since it was made (or
// that has no recorded hash, from an older version).
func verifyPlanFile(plan *db.Operation) error {
	if plan.PlanSHA256 == "" {
		return errors.New("this plan has no recorded checksum; run a new plan and confirm that one")
	}
	sum, err := fileSHA256(plan.PlanFile)
	if err != nil {
		return fmt.Errorf("the saved plan could not be read: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(sum), []byte(plan.PlanSHA256)) != 1 {
		return errors.New("the saved plan file changed since it was made, refusing to apply it; run a new plan")
	}
	return nil
}

func removePlanFile(p string) {
	if p != "" {
		_ = os.Remove(p)
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// prepareWorkspace clones/updates the repository and records on the
// operation which commit it runs against.
func (oh *OperationHandler) prepareWorkspace(operation *db.Operation, repo *models.Repository) (string, error) {
	token, err := oh.gh.Token(context.Background(), repo)
	if err != nil {
		return "", err
	}
	branch := repo.DefaultBranch
	if branch == "" {
		branch = "main"
	}
	localPath, err := git.EnsureWorkspace(repo.FullName, repo.URL, branch, token)
	if err != nil {
		return "", fmt.Errorf("failed to prepare workspace: %w", err)
	}
	sha, err := git.CurrentCommit(localPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve current commit: %w", err)
	}
	oh.operationStore.UpdateCommit(operation.ID, sha)
	operation.CommitSHA = sha
	return localPath, nil
}

// tofuEnv is the operation's environment: the instance's cloud account (its Group's, or
// spec.destination.cloudAccount), TOWERCRANE_* facts about the instance and
// the manifest's spec.variables as TF_VAR_<name>. TowerCrane never stores
// application secrets: code that needs one reads it from the cloud (e.g.
// AWS Secrets Manager). The runner adds what it needs to run the engines
// (the local runner: the server environment minus every secret; a sandbox
// container: nothing of the server).
func (oh *OperationHandler) tofuEnv(repo *models.Repository, app *manifest.Application, live *liveLog) ([]string, error) {
	var env []string

	acct, override, err := oh.cloudAccountFor(repo, app)
	if err != nil {
		return nil, err
	}
	if override != nil && live != nil {
		live.WriteLine(overrideNote(override))
	}
	// Facts code can use, e.g. to keep one state per group: Terragrunt with
	// get_env("TOWERCRANE_GROUP", "default"), OpenTofu with
	// var.towercrane_group (ignored when the code doesn't declare it).
	env = append(env, "TOWERCRANE_APPLICATION="+app.App, "TOWERCRANE_INSTANCE="+app.Metadata.Name)
	if app.Group != "" { // unset (not empty) without groups, so get_env defaults apply
		env = append(env, "TOWERCRANE_GROUP="+app.Group, "TF_VAR_"+manifest.GroupVariable+"="+app.Group)
	}
	if acct != nil {
		env = append(env, "TOWERCRANE_CLOUD_ACCOUNT="+acct.Name)
	}
	if acct != nil {
		secret, err := secrets.Decrypt(acct.SecretEnc)
		if err != nil {
			return nil, err
		}
		creds := cloud.AWSCredentials{
			AccountID: acct.AWSAccountID, AccessKeyID: acct.AccessKeyID, SecretAccessKey: secret,
			Region: acct.Region, EndpointURL: acct.EndpointURL,
		}
		env = append(env, creds.Env()...)
	}

	values := map[string]string{}
	for name, v := range app.Spec.Variables {
		s, err := manifest.VariableValue(v)
		if err != nil {
			return nil, fmt.Errorf("spec.variables.%s: %w", name, err)
		}
		values[name] = s
	}
	for name, value := range values {
		env = append(env, "TF_VAR_"+name+"="+value)
	}
	return env, nil
}
