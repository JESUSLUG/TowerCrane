package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/google/go-github/v56/github"
)

// WebhookHandler receives GitHub webhook deliveries (from the GitHub App, or
// from a repository webhook for repositories connected without the app):
//
//   - push to the default branch: plan every environment and auto-apply the
//     ones that are syncPolicy.apply: auto when the plan passes the policy.
//   - pull_request: evaluate the TowerCrane policy before merge and report
//     it as the `towercrane/policy` commit status.
//   - installation: forget installations that were uninstalled on GitHub.
//
// Every delivery must be signed with GITHUB_WEBHOOK_SECRET; without a
// secret configured, the webhook refuses everything.
type WebhookHandler struct {
	repoStore    *db.RepositoryStore
	userStore    *db.UserStore
	integrations *db.IntegrationStore
	ops          *OperationHandler
	rollouts     *RolloutEngine
	prs          *PRChecker
	gh           *GitHubAccess
	snapshots    *SnapshotStore
	projects     *db.ProjectStore
	secret       string
	deciding     sync.Map // project ID -> *sync.Mutex (see processPush)
	// missed: projects whose new commits could not be evaluated (GitHub was
	// down, TowerCrane restarted): project ID -> []db.RolloutCommit. The next
	// poll or Refresh tries again.
	missed sync.Map
}

func NewWebhookHandler(repoStore *db.RepositoryStore, userStore *db.UserStore, integrations *db.IntegrationStore,
	ops *OperationHandler, rollouts *RolloutEngine, prs *PRChecker, gh *GitHubAccess, snapshots *SnapshotStore,
	projects *db.ProjectStore) *WebhookHandler {
	return &WebhookHandler{
		projects:     projects,
		snapshots:    snapshots,
		rollouts:     rollouts,
		repoStore:    repoStore,
		userStore:    userStore,
		integrations: integrations,
		ops:          ops,
		prs:          prs,
		gh:           gh,
		secret:       os.Getenv("GITHUB_WEBHOOK_SECRET"),
	}
}

type githubPushPayload struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repository"`
}

type githubPullRequestPayload struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	PullRequest struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	} `json:"pull_request"`
	Repository struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repository"`
}

type githubInstallationPayload struct {
	Action       string `json:"action"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
}

func (h *WebhookHandler) HandleGitHubPush(c *gin.Context) {
	if h.secret == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "GITHUB_WEBHOOK_SECRET is not configured"})
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 25<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read request body"})
		return
	}
	if !validSignature(h.secret, body, c.GetHeader("X-Hub-Signature-256")) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid signature"})
		return
	}

	switch c.GetHeader("X-GitHub-Event") {
	case "push":
		h.handlePush(c, body)
	case "pull_request":
		if !PRChecksEnabled() {
			c.JSON(http.StatusOK, gin.H{"message": "pull request checks are disabled (TOWERCRANE_PR_CHECKS)"})
			return
		}
		h.handlePullRequest(c, body)
	case "installation":
		h.handleInstallation(c, body)
	case "ping":
		c.JSON(http.StatusOK, gin.H{"message": "pong"})
	default:
		c.JSON(http.StatusOK, gin.H{"message": "ignored event"})
	}
}

func (h *WebhookHandler) handlePush(c *gin.Context, body []byte) {
	var payload githubPushPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	repo, err := h.repoStore.GetRepositoryByFullName(payload.Repository.FullName)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "repository not connected to TowerCrane, ignoring"})
		return
	}

	defaultBranch := repo.DefaultBranch
	if payload.Repository.DefaultBranch != "" {
		defaultBranch = payload.Repository.DefaultBranch
	}
	if payload.Ref != "refs/heads/"+defaultBranch {
		c.JSON(http.StatusOK, gin.H{"message": "not the default branch, ignoring"})
		return
	}

	go h.onDefaultBranchCommit(repo, payload.After)

	c.JSON(http.StatusAccepted, gin.H{"message": "processing push"})
}

func (h *WebhookHandler) handlePullRequest(c *gin.Context, body []byte) {
	var payload githubPullRequestPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	repo, err := h.repoStore.GetRepositoryByFullName(payload.Repository.FullName)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "repository not connected to TowerCrane, ignoring"})
		return
	}

	defaultBranch := repo.DefaultBranch
	if payload.Repository.DefaultBranch != "" {
		defaultBranch = payload.Repository.DefaultBranch
	}

	switch payload.Action {
	case "opened", "synchronize", "reopened", "edited", "ready_for_review":
		if payload.PullRequest.Base.Ref != defaultBranch {
			// Only PRs into the branch TowerCrane applies from matter. If the
			// base was edited away from it, stop tracking the PR.
			h.prs.Forget(repo, payload.Number)
			c.JSON(http.StatusOK, gin.H{"message": "PR does not target the default branch, ignoring"})
			return
		}
		go h.prs.Check(repo, payload.Number, payload.PullRequest.Head.SHA)
		c.JSON(http.StatusAccepted, gin.H{"message": "evaluating pull request"})
	case "closed":
		h.prs.Forget(repo, payload.Number)
		c.JSON(http.StatusOK, gin.H{"message": "stopped tracking pull request"})
	default:
		c.JSON(http.StatusOK, gin.H{"message": "ignored pull_request action"})
	}
}

func (h *WebhookHandler) handleInstallation(c *gin.Context, body []byte) {
	var payload githubInstallationPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	if payload.Action == "deleted" {
		if err := h.integrations.DeleteInstallation(payload.Installation.ID); err != nil {
			log.Printf("webhook: failed to delete installation %d: %v", payload.Installation.ID, err)
		}
		if err := h.repoStore.ClearInstallation(payload.Installation.ID); err != nil {
			log.Printf("webhook: failed to detach repositories from installation %d: %v", payload.Installation.ID, err)
		}
		if h.gh.app != nil {
			h.gh.app.Forget(payload.Installation.ID)
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": "ok"})
}

func validSignature(secret string, body []byte, header string) bool {
	const prefix = "sha256="
	if len(header) <= len(prefix) || header[:len(prefix)] != prefix {
		return false
	}
	expected := make([]byte, sha256.Size)
	if _, err := hex.Decode(expected, []byte(header[len(prefix):])); err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), expected)
}

// onDefaultBranchCommit reacts to a new commit on a repository's default
// branch, from a push webhook or from polling. Each commit is processed only
// once: every project that uses the repository (as its configuration or as
// a source of code) rolls out.
func (h *WebhookHandler) onDefaultBranchCommit(repo *models.Repository, sha string) {
	if claimed, err := h.claimCommit(repo, sha); err != nil || !claimed {
		return // already handled (webhook and poller both saw it)
	}
	h.onClaimedCommit(repo, sha)
}

// onClaimedCommit keeps the commit's files and rolls out the projects that
// use the repository.
func (h *WebhookHandler) onClaimedCommit(repo *models.Repository, sha string) {
	h.onClaimedCommits(map[*models.Repository]string{repo: sha}, "")
}

// onClaimedCommits keeps the new commits' files and rolls out every project
// that uses any of those repositories, once. forceProject (a project's ID,
// or "") is rolled out planning everything (Refresh with force). It returns
// how many rollouts started, without waiting for them; the error, already
// logged, says that some repository couldn't be read.
func (h *WebhookHandler) onClaimedCommits(commits map[*models.Repository]string, forceProject string) (int, error) {
	var failed error
	ctx := context.Background()
	projects := map[string][]db.RolloutCommit{} // project ID -> its new commits
	for repo, sha := range commits {
		if _, err := h.snapshots.readSnapshot(ctx, h.gh, repo, sha); err != nil {
			log.Printf("webhook: %s: %v", repo.FullName, err)
			failed = fmt.Errorf("%s: %w", repo.FullName, err)
		}
		ids, err := h.projects.ProjectsUsing(repo.ID)
		if err != nil {
			log.Printf("webhook: %s: %v", repo.FullName, err)
			failed = err
			continue
		}
		for _, id := range ids {
			projects[id] = append(projects[id], db.RolloutCommit{RepositoryID: repo.ID, SHA: sha})
		}
	}
	if _, ok := projects[forceProject]; forceProject != "" && !ok {
		projects[forceProject] = nil
	}
	started := 0
	for id, commits := range projects {
		project, err := h.repoStore.GetRepositoryByID(id)
		if err != nil {
			continue
		}
		ok, err := h.processPush(project, id == forceProject, commits)
		if err != nil {
			failed = err
		}
		if ok {
			started++
		}
	}
	return started, failed
}

// claimCommit records sha as handled; false means someone already did, or
// that it only brings states since the previous one (TowerCrane's own
// commits, see localstate.go): there is nothing to plan.
func (h *WebhookHandler) claimCommit(repo *models.Repository, sha string) (bool, error) {
	if sha == "" {
		return true, nil
	}
	claimed, previous, err := h.repoStore.ClaimCommit(repo.ID, sha)
	if err != nil {
		log.Printf("failed to record commit %s for %s: %v", sha, repo.FullName, err)
	}
	if claimed && previous != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		files, err := h.changedFiles(ctx, repo, previous, sha)
		if err == nil && len(files) > 0 && len(withoutState(files)) == 0 {
			if _, err := h.snapshots.readSnapshot(ctx, h.gh, repo, sha); err != nil {
				log.Printf("webhook: %s: %v", repo.FullName, err)
			}
			return false, nil
		}
	}
	return claimed, err
}

// processPush starts the rollout of a project (its configuration
// repository) at the current commits of its repositories. What is merged
// is the policy: there is no second approval in TowerCrane.
//
// planAll plans every Application (Refresh with force); otherwise only the
// ones the new commits can affect are planned (see affected.go) and the
// rest are "unchanged".
//
// commits are the new commits behind it, if any. It returns whether a rollout
// started: a merge without anything to deploy starts none.
func (h *WebhookHandler) processPush(project *models.Repository, planAll bool, commits []db.RolloutCommit) (bool, error) {
	defer h.decide(project)()
	v, again := h.missed.LoadAndDelete(project.ID)
	if again {
		commits = append(slices.Clone(v.([]db.RolloutCommit)), commits...)
	}
	ev, err := h.evaluate(project, planAll)
	if err == nil && !again {
		// Code that can't be read: maybe only for a moment. If it still can't
		// the next time, its Applications are planned and show the problem,
		// and the others go on.
		err = ev.unread()
	}
	if err != nil {
		h.missed.Store(project.ID, commits)
		return false, err
	}
	if !planAll {
		if !ev.somethingNew() {
			log.Printf("rollout: %s %s: nothing to deploy", project.FullName, short(ev.configHead))
			return false, nil
		}
		for _, in := range ev.inputs {
			if why := ev.reasons[in.App.Metadata.Name]; why != "" {
				log.Printf("rollout: %s %s: planning %s (%s)", project.FullName, short(ev.configHead), in.App.Metadata.Name, why)
			}
		}
	}
	return h.rollouts.Start(project, ev.configHead, ev.apps, ev.reasons, ev.codeHeads, ev.prunes, commits), nil
}

// RecheckAll makes the next poll or Refresh look at every project that was
// already rolled out once, even without new commits: the last ones may have
// arrived right before TowerCrane stopped.
func (h *WebhookHandler) RecheckAll() {
	projects, err := h.projects.List()
	if err != nil {
		log.Printf("rollout: %v", err)
		return
	}
	for _, p := range projects {
		if latest, err := h.rollouts.store.ListByRepository(p.ID, 1); err == nil && len(latest) > 0 {
			h.missed.Store(p.ID, []db.RolloutCommit(nil))
		}
	}
}

// retryMissed evaluates a missed project again. It returns whether a rollout
// started.
func (h *WebhookHandler) retryMissed(projectID string) (bool, error) {
	if _, ok := h.missed.Load(projectID); !ok {
		return false, nil
	}
	project, err := h.repoStore.GetRepositoryByID(projectID)
	if err != nil {
		h.missed.Delete(projectID) // disconnected
		return false, nil
	}
	return h.processPush(project, false, nil)
}

// decide lets one decision at a time run per project (each one compares with
// the rollout the previous one started) and returns how to end it.
func (h *WebhookHandler) decide(project *models.Repository) func() {
	v, _ := h.deciding.LoadOrStore(project.ID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// evaluate reads a project at the current commits of its repositories.
// With all (everything is planned anyway) nothing is compared: reasons is nil.
func (h *WebhookHandler) evaluate(project *models.Repository, all bool) (*evaluation, error) {
	ctx := context.Background()

	// The configuration's files (manifests) at its current commit.
	snap, err := h.snapshots.readSnapshot(ctx, h.gh, project, "")
	if err != nil {
		log.Printf("rollout: %s: %v", project.FullName, err)
		return nil, fmt.Errorf("%s: %w", project.FullName, err)
	}
	configFiles, configHead := snap.Files, snap.SHA

	layout := h.projects.Layout(project.ID)
	apps := manifest.LoadIn(configFiles, layout)
	for _, err := range apps.Errors {
		log.Printf("rollout: %s: invalid manifest: %v", project.FullName, err)
	}

	// Ephemeral Applications (lifecycle: job) only exist while their Job
	// keeps them up: a merge never applies them.
	rolled := make([]*manifest.Application, 0, len(apps.Apps))
	for _, a := range apps.Apps {
		if a.Spec.Lifecycle != manifest.LifecycleJob {
			rolled = append(rolled, a)
		}
	}

	rollouts, err := h.rollouts.store.ListByRepository(project.ID, 1)
	if err != nil {
		log.Printf("rollout: %s: %v", project.FullName, err)
		return nil, err
	}
	var latest *db.Rollout
	if len(rollouts) > 0 {
		latest = rollouts[0]
	}

	// Each Application's code: its repository's current commit and files.
	inputs := make([]appInputs, 0, len(rolled))
	codeHeads := map[string]codeHead{}
	// Applications whose code is gone (nothing left in source.path), only
	// when their code repository could be read: an unreadable repository
	// must never look like deleted code.
	codeGone := map[string]*manifest.Application{}
	for _, a := range rolled {
		in := appInputs{App: a, Files: configFiles, CodeRepo: project.FullName, CodeHead: configHead}
		var codeFiles map[string]string
		if code, err := h.ops.codeRepo(project, a); err != nil {
			log.Printf("rollout: %s: %s: %v", project.FullName, a.Metadata.Name, err) // its plan will fail with it
		} else if code.ID != project.ID {
			cs, err := h.snapshots.readSnapshot(ctx, h.gh, code, "")
			if err != nil {
				log.Printf("rollout: %s: %s: %v", project.FullName, code.FullName, err)
				in.CodeRepo, in.CodeHead, in.CodeErr = code.FullName, "", err
			} else {
				in.Files, in.CodeRepo, in.CodeHead = mergeProjectFiles(configFiles, cs.Files, layout), code.FullName, cs.SHA
				codeFiles = cs.Files
			}
		} else {
			codeFiles = configFiles
		}
		if codeFiles != nil {
			if codeIsGone(a, codeFiles) {
				codeGone[a.Metadata.Name] = a
			} else {
				in.CodeBack = pendingDestroy(latest, a.Metadata.Name)
			}
		}
		if in.Settled, err = h.rollouts.store.LastSettled(project.ID, a.Metadata.Name); err != nil {
			log.Printf("rollout: %s: %v", project.FullName, err)
		}
		codeHeads[a.Metadata.Name] = codeHead{Repo: in.CodeRepo, SHA: in.CodeHead}
		inputs = append(inputs, in)
	}

	ev := &evaluation{configRepo: project.FullName, configHead: configHead, apps: rolled, inputs: inputs, codeHeads: codeHeads,
		prunes: h.prunesFor(project, configHead, codeGone), changes: h.compareFunc(ctx, project), before: h.manifestFunc(ctx, project)}
	if all {
		return ev, nil
	}
	ev.reasons = affectedApps(inputs, ev.configRepo, configHead, ev.changes, ev.before)
	ev.latest = latest
	if pm, err := manifest.FindProject(configFiles); err == nil && pm != nil {
		ev.projectFile = pm.File
	}
	return ev, nil
}

// prunesFor decides what the rollout does with the Applications whose code
// is gone (see prune.go): destroy the applied ones, skip the ones TowerCrane
// already destroyed. Never applied ones are planned as usual.
func (h *WebhookHandler) prunesFor(project *models.Repository, head string, codeGone map[string]*manifest.Application) map[string]pruneItem {
	prunes := map[string]pruneItem{}
	destroyed := map[string]*manifest.Application{}
	lastApply := map[string]*db.Operation{}
	for name, a := range codeGone {
		switch state, last := h.pruneState(project.ID, name); state {
		case pruneDestroy:
			destroyed[name], lastApply[name] = a, last
		case pruneGone:
			prunes[name] = pruneItem{Status: db.ItemUnchanged,
				Message: fmt.Sprintf("Not planned: destroyed, and its code (%s) is still gone", a.Spec.Source.Path)}
		}
	}
	for name, a := range destroyed {
		it := pruneItem{Destroy: true, DependsOn: pruneDeps(name, destroyed), SourceSHA: lastApply[name].SourceCommitSHA}
		if h.keptAfterRejection(project.ID, name, lastApply[name]) {
			it.Status = db.ItemRejected
			it.Message = "Kept: its syncPolicy rejects destroying it, so its resources stay in the cloud (retry to plan again)"
		} else {
			log.Printf("rollout: %s %s: the code of %s (%s) is gone: planning its destroy", project.FullName, short(head), name, a.Spec.Source.Path)
		}
		prunes[name] = it
	}
	return prunes
}

// compareFunc lists the files changed between two commits of a repository
// with GitHub's compare API (one call per pair, cached for the rollout).
func (h *WebhookHandler) compareFunc(ctx context.Context, project *models.Repository) changesFunc {
	type result struct {
		files []string
		err   error
	}
	cache := map[string]result{}
	return func(repoName, base, head string) ([]string, error) {
		key := repoName + " " + base + " " + head
		if r, ok := cache[key]; ok {
			return r.files, r.err
		}
		var r result
		repo := project
		if !sameRepo(repoName, project.FullName) {
			repo, r.err = h.repoStore.GetRepositoryByFullName(repoName)
		}
		if r.err == nil {
			r.files, r.err = h.changedFiles(ctx, repo, base, head)
			r.files = withoutState(r.files)
		}
		cache[key] = r
		return r.files, r.err
	}
}

// manifestFunc reads a manifest of a project at an older commit (one call per
// file and commit, cached for the rollout).
func (h *WebhookHandler) manifestFunc(ctx context.Context, project *models.Repository) manifestFunc {
	type result struct {
		content string
		err     error
	}
	cache := map[string]result{}
	return func(file, sha string) (string, error) {
		key := file + " " + sha
		r, ok := cache[key]
		if !ok {
			var client *git.GitHubClient
			if client, r.err = h.gh.Client(ctx, project); r.err == nil {
				r.content, r.err = client.GetFileContent(ctx, project.Owner, project.Name, sha, file)
			}
			cache[key] = r
		}
		return r.content, r.err
	}
}

// changedFiles lists the files changed between two commits, both paths of a
// rename included.
func (h *WebhookHandler) changedFiles(ctx context.Context, repo *models.Repository, base, head string) ([]string, error) {
	client, err := h.gh.Client(ctx, repo)
	if err != nil {
		return nil, err
	}
	comp, _, err := client.Raw().Repositories.CompareCommits(ctx, repo.Owner, repo.Name, base, head, &github.ListOptions{PerPage: 100})
	if err != nil {
		return nil, err
	}
	if len(comp.Files) >= 300 { // GitHub's limit: the list may be incomplete
		return nil, fmt.Errorf("more than 300 files changed")
	}
	var files []string
	for _, f := range comp.Files {
		files = append(files, f.GetFilename())
		if prev := f.GetPreviousFilename(); prev != "" {
			files = append(files, prev)
		}
	}
	return files, nil
}

func webhookSecretConfigured() bool { return os.Getenv("GITHUB_WEBHOOK_SECRET") != "" }
