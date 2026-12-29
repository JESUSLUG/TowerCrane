package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/go-github/v56/github"
)

// PRCommentsEnabled reports whether TowerCrane comments on merged pull
// requests (TOWERCRANE_PR_COMMENTS). Off by default: it writes on the
// repositories and needs the GitHub App's "Pull requests: write" permission.
func PRCommentsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TOWERCRANE_PR_COMMENTS"))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// PRCommenter tells the pull request whose merge started a rollout when an
// Application it affects waits for a "yes", fails or is blocked, and when all
// of them ended. A comment only has each Application's status and links to TowerCrane, never the plan
// or an error: the repository may be public.
type PRCommenter struct {
	repos    *db.RepositoryStore
	projects *db.ProjectStore
	gh       *GitHubAccess
}

func NewPRCommenter(repos *db.RepositoryStore, projects *db.ProjectStore, gh *GitHubAccess) *PRCommenter {
	return &PRCommenter{repos: repos, projects: projects, gh: gh}
}

// Comment comments on the pull request of one of the rollout's commits. news
// are the items that made it necessary.
func (p *PRCommenter) Comment(r *db.Rollout, c db.RolloutCommit, news []*db.RolloutItem) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	project, err := p.projects.Get(r.RepositoryID)
	if err != nil {
		return err
	}
	repo, err := p.repos.GetRepositoryByID(c.RepositoryID)
	if err != nil {
		return err
	}
	if repo.InstallationID == 0 {
		return nil // without the GitHub App it would be signed by the person who connected it
	}
	body := prComment(project.Name, c, r, os.Getenv("FRONTEND_URL"))
	if err := p.comment(ctx, repo, c.SHA, body, commentMark(r, c, news)); err != nil {
		return fmt.Errorf("%s@%s: %w", repo.FullName, short(c.SHA), err)
	}
	return nil
}

// toComment says which commits a new rollout comments about, and about which
// Applications: the new ones, and the ones of the latest rollout for what
// hadn't ended well there. It is planned again with this one, and nobody else
// would be told how it ends.
func (h *WebhookHandler) toComment(ev *evaluation, project *models.Repository, commits []db.RolloutCommit) []db.RolloutCommit {
	if h.rollouts.comment == nil {
		return nil
	}
	var out []db.RolloutCommit
	for _, c := range commits {
		repo := project
		if c.RepositoryID != project.ID {
			var err error
			if repo, err = h.repoStore.GetRepositoryByID(c.RepositoryID); err != nil {
				log.Printf("pr-comment: %v", err)
				continue
			}
		}
		if c.Applications = ev.affectedBy(c, repo.FullName); c.SHA != "" && len(c.Applications) > 0 {
			out = append(out, c)
		}
	}
	if ev.latest == nil {
		return out
	}
	pending := map[string]bool{}
	for _, it := range ev.latest.Items {
		pending[it.Application] = !db.ItemSucceeded(it.Status)
	}
	var older []db.RolloutCommit
	for _, c := range ev.latest.Commits {
		c.Applications = slices.DeleteFunc(slices.Clone(c.Applications), func(a string) bool { return !pending[a] })
		older = append(older, c)
	}
	return withOlderCommits(out, older)
}

// withOlderCommits adds older commits to the new ones, without the
// Applications the new ones affect: from now on, their pull requests are the
// ones told about them.
func withOlderCommits(commits, older []db.RolloutCommit) []db.RolloutCommit {
	covered := map[string]bool{}
	for _, c := range commits {
		for _, a := range c.Applications {
			covered[a] = true
		}
	}
	out := slices.Clone(commits)
	for _, c := range older {
		c.Applications = slices.DeleteFunc(slices.Clone(c.Applications), func(a string) bool { return covered[a] })
		if len(c.Applications) == 0 {
			continue
		}
		same := slices.IndexFunc(out, func(o db.RolloutCommit) bool { return o.RepositoryID == c.RepositoryID && o.SHA == c.SHA })
		if same >= 0 {
			out[same].Applications = append(slices.Clone(out[same].Applications), c.Applications...)
		} else {
			out = append(out, c)
		}
	}
	return out
}

// newsFor are the items a commit affects whose status its pull request wasn't
// told: the ones that need someone (they wait for a "yes", failed or were
// blocked) and, once all of them ended, how each one did. While one of them
// can still move there are none, so they are told together; the rest of the
// rollout isn't waited for. Of a superseded
// rollout, only that everything ended well: the newer one goes on with the
// rest (see toComment).
func newsFor(r *db.Rollout, c db.RolloutCommit, told map[string]string) []*db.RolloutItem {
	var affected []*db.RolloutItem
	ended, well := true, true
	for _, it := range r.Items {
		if it.Status == db.ItemUnchanged || !slices.Contains(c.Applications, it.Application) {
			continue
		}
		affected = append(affected, it)
		ended = ended && db.ItemFinished(it.Status)
		well = well && db.ItemSucceeded(it.Status)
	}
	if r.Status == "superseded" && !well {
		return nil
	}
	if slices.ContainsFunc(affected, moving(r)) {
		return nil
	}
	return slices.DeleteFunc(affected, func(it *db.RolloutItem) bool {
		needsSomeone := it.Status == db.ItemAwaitingYes || (db.ItemFinished(it.Status) && !db.ItemSucceeded(it.Status))
		return told[it.Application] == it.Status || !(ended || needsSomeone)
	})
}

// moving says which items of a rollout go on without anyone: they are running,
// or will be started or skipped.
func moving(r *db.Rollout) func(*db.RolloutItem) bool {
	items := map[string]*db.RolloutItem{}
	for _, it := range r.Items {
		items[it.Application] = it
	}
	var moves func(it *db.RolloutItem) bool
	moves = func(it *db.RolloutItem) bool {
		if it.Status != db.ItemWaiting {
			return it.Status == db.ItemPlanning || it.Status == db.ItemApplying
		}
		ready := !it.Paused
		for _, name := range it.DependsOn {
			switch d := items[name]; {
			case d == nil:
				return false
			case db.ItemSucceeded(d.Status):
			case db.ItemFinished(d.Status) || moves(d):
				return true // it will be skipped, or its turn may come
			default:
				ready = false
			}
		}
		return ready
	}
	return moves
}

// commentRetry is when to try again a comment that failed.
type commentRetry struct {
	at   time.Time
	wait time.Duration
}

const (
	retellEvery   = time.Minute    // how often pending comments are looked for
	retellMaxWait = time.Hour      // between two tries of the same comment
	retellFor     = 24 * time.Hour // after a rollout ended, it is too late
)

// tell comments what is new on the pull requests of a rollout. What was told is recorded only after commenting, so what
// failed is tried again (RetryComments, with retry). A failure never affects
// the rollout.
func (e *RolloutEngine) tell(rolloutID string, retry bool) {
	if e.comment == nil {
		return
	}
	e.telling.Lock()
	defer e.telling.Unlock()
	r, err := e.store.Get(rolloutID)
	if err != nil {
		return
	}
	for _, c := range r.Commits {
		told, err := e.store.Told(r.RepositoryID, c)
		if err != nil {
			log.Printf("pr-comment: rollout %s: %v", r.ID, err)
			return
		}
		news := newsFor(r, c, told)
		key := r.RepositoryID + " " + c.RepositoryID + " " + c.SHA
		last := e.retellAt[key]
		if len(news) == 0 || (retry && last != nil && time.Now().Before(last.at)) {
			continue
		}
		if err = e.comment(r, c, news); err == nil {
			err = e.store.SetTold(r.RepositoryID, c, news)
		}
		if err == nil {
			delete(e.retellAt, key)
			continue
		}
		wait := retellEvery
		if last != nil {
			wait = min(2*last.wait, retellMaxWait)
		}
		if e.retellAt == nil {
			e.retellAt = map[string]*commentRetry{}
		}
		e.retellAt[key] = &commentRetry{at: time.Now().Add(wait), wait: wait}
		log.Printf("pr-comment: rollout %s: %v (trying again in %s)", r.ID, err, wait)
	}
}

// RetryComments keeps trying the comments that couldn't be posted, also the
// ones a restart left pending.
func (e *RolloutEngine) RetryComments(ctx context.Context) {
	ticker := time.NewTicker(retellEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.retryComments()
		}
	}
}

func (e *RolloutEngine) retryComments() {
	ids, err := e.store.ToTell(time.Now().Add(-retellFor))
	if err != nil {
		log.Printf("pr-comment: %v", err)
		return
	}
	for _, id := range ids {
		e.tell(id, true)
	}
}

// comment tries again once, with a new token, when GitHub denies it: a token
// keeps the permissions it was created with, and the cached one may be older
// than the permission.
func (p *PRCommenter) comment(ctx context.Context, repo *models.Repository, sha, body, mark string) error {
	try := func() error {
		client, err := p.gh.Client(ctx, repo)
		if err != nil {
			return err
		}
		return commentOnMergedPR(ctx, client.Raw(), repo, sha, body, mark)
	}
	err := try()
	if errors.Is(err, errCommentDenied) {
		p.gh.Forget(repo)
		err = try()
	}
	return err
}

// errCommentDenied: GitHub answered 403 to a comment.
var errCommentDenied = errors.New("the GitHub App needs \"Pull requests: Read and write\", accepted in the installation")

// commentOnMergedPR comments on the pull request whose merge produced a
// commit. A commit pushed without one has nowhere to comment: not an error.
// mark, hidden in the comment, tells whether it is already there: GitHub may
// have posted it and failed to answer.
func commentOnMergedPR(ctx context.Context, gh *github.Client, repo *models.Repository, sha, body, mark string) error {
	pulls, _, err := gh.PullRequests.ListPullRequestsWithCommit(ctx, repo.Owner, repo.Name, sha, nil)
	if err != nil {
		return fmt.Errorf("failed to find its pull request: %w", err)
	}
	for _, pr := range pulls {
		if pr.MergedAt == nil || pr.GetMergeCommitSHA() != sha {
			continue
		}
		posted, err := hasComment(ctx, gh, repo, pr, mark)
		if err == nil && !posted {
			body := body + "\n" + mark
			_, _, err = gh.Issues.CreateComment(ctx, repo.Owner, repo.Name, pr.GetNumber(), &github.IssueComment{Body: &body})
		}
		var denied *github.ErrorResponse
		if errors.As(err, &denied) && denied.Response != nil && denied.Response.StatusCode == http.StatusForbidden {
			return fmt.Errorf("not allowed to comment on #%d: %w (%w)", pr.GetNumber(), errCommentDenied, err)
		}
		return err
	}
	return nil
}

// hasComment looks for a comment with a mark since the pull request was merged.
func hasComment(ctx context.Context, gh *github.Client, repo *models.Repository, pr *github.PullRequest, mark string) (bool, error) {
	opts := &github.IssueListCommentsOptions{Since: &pr.MergedAt.Time, ListOptions: github.ListOptions{PerPage: 100}}
	for {
		comments, resp, err := gh.Issues.ListComments(ctx, repo.Owner, repo.Name, pr.GetNumber(), opts)
		if err != nil {
			return false, err
		}
		for _, c := range comments {
			if strings.Contains(c.GetBody(), mark) {
				return true, nil
			}
		}
		if resp.NextPage == 0 {
			return false, nil
		}
		opts.Page = resp.NextPage
	}
}

// commentMark identifies a comment by its news: the Applications, their
// status and the operations they come from.
func commentMark(r *db.Rollout, c db.RolloutCommit, news []*db.RolloutItem) string {
	h := sha256.New()
	fmt.Fprintln(h, r.RepositoryID, c.RepositoryID, c.SHA)
	for _, it := range news {
		fmt.Fprintln(h, it.Application, it.Status, it.PlanOpID, it.ApplyOpID)
	}
	return fmt.Sprintf("<!-- towercrane:%x -->", h.Sum(nil))
}

// prResult is how a comment says each outcome.
var prResult = map[string]string{
	db.ItemAwaitingYes: "⏳ Waiting for approval",
	db.ItemApplied:     "✅ Applied",
	db.ItemDestroyed:   "✅ Destroyed",
	db.ItemNoChanges:   "✅ No changes",
	db.ItemBlocked:     "❌ Not applied: blocked",
	db.ItemRejected:    "❌ Not applied: rejected",
	db.ItemFailed:      "❌ Failed",
	db.ItemDiscarded:   "❌ Not applied: discarded",
	db.ItemSkipped:     "❌ Not applied: something it depends on wasn't",
	db.ItemWaiting:     "Not started yet",
	db.ItemPlanning:    "Planning",
	db.ItemApplying:    "Applying",
}

// maxCommentRows keeps a comment readable (and under GitHub's size limit).
const maxCommentRows = 50

// prComment renders a rollout for the pull request of a commit. Applications
// the commit didn't affect are left out.
func prComment(project string, c db.RolloutCommit, r *db.Rollout, frontend string) string {
	link := func(text, opID string) string {
		if frontend == "" || opID == "" {
			return ""
		}
		return fmt.Sprintf("[%s](%s/projects/%s/operations/%s)", text, strings.TrimRight(frontend, "/"),
			url.PathEscape(r.RepositoryID), url.PathEscape(opID))
	}

	var rows []string
	waiting, destroy, failed := false, false, false
	for _, it := range r.Items {
		if it.Status == db.ItemUnchanged || !slices.Contains(c.Applications, it.Application) {
			continue
		}
		failed = failed || (db.ItemFinished(it.Status) && !db.ItemSucceeded(it.Status))
		result := prResult[it.Status]
		if it.Status == db.ItemAwaitingYes {
			waiting = true
			if it.Prune {
				destroy, result = true, "⚠️ Waiting for approval to **destroy** it"
			}
		}
		links := link("Plan", it.PlanOpID)
		if apply := link("Apply", it.ApplyOpID); apply != "" {
			links += " · " + apply
		}
		rows = append(rows, fmt.Sprintf("| `%s` | %s | %s |", it.Application, result, links))
	}

	title := "✅ Finished: everything this merge affects is up to date."
	switch {
	case destroy:
		title = "⚠️ A plan that **destroys** resources waits for approval in TowerCrane: their code was deleted."
	case waiting:
		title = "⏳ The plan is ready and waits for approval in TowerCrane."
	case failed:
		title = "❌ Not everything this merge affects was applied. Open the operation to see why."
	}
	more := ""
	if n := len(rows) - maxCommentRows; n > 0 {
		rows, more = rows[:maxCommentRows], fmt.Sprintf("\n…and %d more.\n", n)
	}
	return fmt.Sprintf("**TowerCrane** · project `%s` · commit %s\n\n%s\n\n| Application | Result | |\n|---|---|---|\n%s\n%s",
		project, c.SHA, title, strings.Join(rows, "\n"), more)
}
