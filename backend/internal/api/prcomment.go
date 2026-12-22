package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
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

// PRCommenter tells the pull request whose merge started a rollout how it
// is going: when a plan waits for a "yes" and when the rollout ends. A
// comment only has each Application's status and links to TowerCrane, never
// the plan or an error: the repository may be public.
type PRCommenter struct {
	repos    *db.RepositoryStore
	projects *db.ProjectStore
	gh       *GitHubAccess
}

func NewPRCommenter(repos *db.RepositoryStore, projects *db.ProjectStore, gh *GitHubAccess) *PRCommenter {
	return &PRCommenter{repos: repos, projects: projects, gh: gh}
}

// Announce comments on the pull request of each commit that started the
// rollout. A failure is only logged: comments never affect the rollout.
func (p *PRCommenter) Announce(r *db.Rollout) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	project, err := p.projects.Get(r.RepositoryID)
	if err != nil {
		log.Printf("pr-comment: rollout %s: %v", r.ID, err)
		return
	}
	for _, c := range r.Commits {
		repo, err := p.repos.GetRepositoryByID(c.RepositoryID)
		if err != nil {
			log.Printf("pr-comment: rollout %s: %v", r.ID, err)
			continue
		}
		if repo.InstallationID == 0 {
			continue // without the GitHub App it would be signed by the person who connected it
		}
		body := prComment(project.Name, c.SHA, r, os.Getenv("FRONTEND_URL"))
		if err := p.comment(ctx, repo, c.SHA, body); err != nil {
			log.Printf("pr-comment: %s@%s: %v", repo.FullName, short(c.SHA), err)
		}
	}
}

// comment tries again once, with a new token, when GitHub denies it: a token
// keeps the permissions it was created with, and the cached one may be older
// than the permission.
func (p *PRCommenter) comment(ctx context.Context, repo *models.Repository, sha, body string) error {
	try := func() error {
		client, err := p.gh.Client(ctx, repo)
		if err != nil {
			return err
		}
		return commentOnMergedPR(ctx, client.Raw(), repo, sha, body)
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
func commentOnMergedPR(ctx context.Context, gh *github.Client, repo *models.Repository, sha, body string) error {
	pulls, _, err := gh.PullRequests.ListPullRequestsWithCommit(ctx, repo.Owner, repo.Name, sha, nil)
	if err != nil {
		return fmt.Errorf("failed to find its pull request: %w", err)
	}
	for _, pr := range pulls {
		if pr.MergedAt == nil || pr.GetMergeCommitSHA() != sha {
			continue
		}
		_, _, err := gh.Issues.CreateComment(ctx, repo.Owner, repo.Name, pr.GetNumber(), &github.IssueComment{Body: &body})
		var denied *github.ErrorResponse
		if errors.As(err, &denied) && denied.Response != nil && denied.Response.StatusCode == http.StatusForbidden {
			return fmt.Errorf("not allowed to comment on #%d: %w (%w)", pr.GetNumber(), errCommentDenied, err)
		}
		return err
	}
	return nil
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
	db.ItemSkipped:     "❌ Not applied: skipped",
	db.ItemWaiting:     "Not started yet",
	db.ItemPlanning:    "Planning",
	db.ItemApplying:    "Applying",
}

// maxCommentRows keeps a comment readable (and under GitHub's size limit).
const maxCommentRows = 50

// prComment renders a rollout for a pull request. Applications the commit
// didn't affect are left out.
func prComment(project, sha string, r *db.Rollout, frontend string) string {
	link := func(text, opID string) string {
		if frontend == "" || opID == "" {
			return ""
		}
		return fmt.Sprintf("[%s](%s/projects/%s/operations/%s)", text, strings.TrimRight(frontend, "/"),
			url.PathEscape(r.RepositoryID), url.PathEscape(opID))
	}

	var rows []string
	waiting, failed := false, false
	for _, it := range r.Items {
		if it.Status == db.ItemUnchanged {
			continue
		}
		waiting = waiting || it.Status == db.ItemAwaitingYes
		failed = failed || (db.ItemFinished(it.Status) && !db.ItemSucceeded(it.Status))
		links := link("Plan", it.PlanOpID)
		if apply := link("Apply", it.ApplyOpID); apply != "" {
			links += " · " + apply
		}
		rows = append(rows, fmt.Sprintf("| `%s` | %s | %s |", it.Application, prResult[it.Status], links))
	}

	title := "✅ Done."
	switch {
	case waiting:
		title = "⏳ The plan is ready and waits for approval in TowerCrane."
	case failed:
		title = "❌ Finished, but not everything was applied. Open the operation to see why."
	}
	more := ""
	if n := len(rows) - maxCommentRows; n > 0 {
		rows, more = rows[:maxCommentRows], fmt.Sprintf("\n…and %d more.\n", n)
	}
	return fmt.Sprintf("**TowerCrane** · project `%s` · commit %s\n\n%s\n\n| Application | Result | |\n|---|---|---|\n%s\n%s",
		project, sha, title, strings.Join(rows, "\n"), more)
}
