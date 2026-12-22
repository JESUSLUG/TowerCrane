package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/google/go-github/v56/github"
)

// Local state in git (spec.commitLocalState of the Project manifest).
//
// After an apply or destroy TowerCrane opens a pull request with the state
// file and merges it. Until it is merged git has an older state, and every
// update of the clone brings that one back, so TowerCrane keeps its own copy
// outside the clone and puts the newest of both in place before running.

// stateCopies is where the copies live: not a clone (a GitHub owner can't
// start with a dot).
const stateCopies = ".states"

// isStateFile reports a state file: TowerCrane commits them, so they are
// never a change to plan or to check against the editScope.
func isStateFile(p string) bool {
	return strings.HasSuffix(p, ".tfstate") || strings.HasSuffix(p, ".tfstate.backup")
}

// withoutState drops the state files of a list of changed files.
func withoutState(files []string) []string {
	return slices.DeleteFunc(slices.Clone(files), isStateFile)
}

// onlyStateChanged reports whether two commits of a clone differ only in
// state files.
func onlyStateChanged(dir, a, b string) bool {
	if a == b {
		return true
	}
	files, err := git.ChangedFiles(dir, a, b)
	return err == nil && len(files) > 0 && len(withoutState(files)) == 0
}

// commitsLocalState reads spec.commitLocalState of the Project manifest.
func commitsLocalState(files map[string]string) (bool, error) {
	p, err := manifest.FindProject(files)
	if err != nil || p == nil {
		return false, err
	}
	return p.Spec.CommitLocalState, nil
}

// stateCopy is TowerCrane's own copy of one local state.
type stateCopy struct {
	file string // on the server
	meta stateMeta
}

type stateMeta struct {
	// Known are the hashes of every version seen in git or proposed to it.
	// One of them in git is never newer than the copy.
	Known []string `json:"known"`
	// InGit is the copy's hash once git had it: nothing is pending.
	InGit string `json:"in_git"`
	// Proposed is the hash in the open pull request, if one waits.
	Proposed string `json:"proposed,omitempty"`
}

func openStateCopy(repo, localPath string) *stateCopy {
	c := &stateCopy{file: filepath.Join(git.WorkspaceRoot(), stateCopies, filepath.FromSlash(repo), filepath.FromSlash(localPath))}
	if data, err := os.ReadFile(c.file + ".json"); err == nil {
		_ = json.Unmarshal(data, &c.meta)
	}
	return c
}

func (c *stateCopy) read() ([]byte, error) { return os.ReadFile(c.file) }

func (c *stateCopy) write(data []byte) error {
	if err := os.MkdirAll(filepath.Dir(c.file), 0o700); err != nil {
		return err
	}
	if err := writeAtomic(c.file, data); err != nil {
		return err
	}
	return c.saveMeta()
}

func (c *stateCopy) saveMeta() error {
	data, err := json.Marshal(c.meta)
	if err != nil {
		return err
	}
	return writeAtomic(c.file+".json", data)
}

func (c *stateCopy) know(hash string) {
	if !slices.Contains(c.meta.Known, hash) {
		c.meta.Known = append(c.meta.Known, hash)
	}
}

// writeAtomic never leaves half a state behind.
func writeAtomic(file string, data []byte) error {
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// newerState reports whether b continues the same state as a. An encrypted
// state keeps both fields readable.
func newerState(a, b []byte) bool {
	type head struct {
		Serial  int64  `json:"serial"`
		Lineage string `json:"lineage"`
	}
	var ha, hb head
	return json.Unmarshal(a, &ha) == nil && json.Unmarshal(b, &hb) == nil &&
		ha.Lineage != "" && ha.Lineage == hb.Lineage && hb.Serial > ha.Serial
}

// errStateConflict: git and TowerCrane's copy both changed.
var errStateConflict = errors.New("the state in git and TowerCrane's copy changed separately")

// reconcile puts the newest state in the clone. inGit is the version of the
// commit being used (nil: the file isn't in git). It returns the content to
// use, nil when TowerCrane has no copy (the clone's file, if any, is it).
func (c *stateCopy) reconcile(inGit []byte) ([]byte, error) {
	mine, err := c.read()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if inGit == nil {
		return mine, nil
	}
	theirs, own := hashOf(inGit), hashOf(mine)
	switch {
	case theirs == own:
		if c.meta.InGit != own {
			c.meta.InGit = own
			c.know(own)
			return mine, c.saveMeta()
		}
		return mine, nil
	case slices.Contains(c.meta.Known, theirs):
		return mine, nil // an older version: its pull request isn't merged yet
	case c.meta.InGit == own && newerState(mine, inGit):
		// Someone applied outside TowerCrane and committed the result.
		return inGit, c.take(inGit)
	}
	return nil, errStateConflict
}

// take makes git's version TowerCrane's copy.
func (c *stateCopy) take(inGit []byte) error {
	h := hashOf(inGit)
	c.meta.InGit = h
	c.know(h)
	return c.write(inGit)
}

// restoreStates puts TowerCrane's copies in the clone, before the engine
// runs. A conflict only matters to the operation that uses that state, so
// it is kept for checkState.
func restoreStates(ws *appWorkspace) error {
	commit, err := commitsLocalState(ws.Files)
	if err != nil || !commit {
		return err
	}
	ws.CommitState = true
	root := filepath.Join(git.WorkspaceRoot(), stateCopies, filepath.FromSlash(ws.Code.FullName))
	return filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(file, ".tfstate") {
			return err
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		p := filepath.ToSlash(rel)
		tracked, err := git.IsTracked(ws.CodePath, p)
		if err != nil {
			return err
		}
		inClone := filepath.Join(ws.CodePath, rel)
		if err := iac.NoLinks(ws.CodePath, p); err != nil {
			return err
		}
		var inGit []byte
		if tracked {
			if inGit, err = os.ReadFile(inClone); err != nil {
				return err
			}
		}
		use, err := openStateCopy(ws.Code.FullName, p).reconcile(inGit)
		if errors.Is(err, errStateConflict) {
			if ws.StateConflicts == nil {
				ws.StateConflicts = map[string][]byte{}
			}
			ws.StateConflicts[p] = inGit // stays in the clone
			return nil
		}
		if err != nil || use == nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(inClone), 0o700); err != nil {
			return err
		}
		return writeAtomic(inClone, use)
	})
}

// checkCommittedState settles a conflict found by restoreStates: it stops,
// or in an emergency takes the state in git (keeping the other aside).
func checkCommittedState(op *db.Operation, ws *appWorkspace, localPath string, live *liveLog) error {
	inGit, conflict := ws.StateConflicts[localPath]
	if !conflict {
		return nil
	}
	if !op.Emergency {
		return fmt.Errorf("Blocked: %s in %s and TowerCrane's copy of it changed separately, and only one says what exists. "+
			"If the one in git is right, an admin runs an emergency plan, which takes it; if not, revert it in git", localPath, ws.Code.FullName)
	}
	c := openStateCopy(ws.Code.FullName, localPath)
	aside := fmt.Sprintf("%s.replaced-%d", c.file, time.Now().Unix())
	if err := os.Rename(c.file, aside); err != nil {
		return err
	}
	live.WriteLine("Using the state in git. TowerCrane's copy is kept on the server: " + filepath.Base(aside))
	return c.take(inGit)
}

// keepState copies the local state an operation left in the clone and
// proposes it to git, when git doesn't have it yet.
// The cloud already changed: a failure is a warning, the copy is what the
// next operation uses.
func (oh *OperationHandler) keepState(op *db.Operation, ws *appWorkspace, live *liveLog) {
	if !ws.CommitState || ws.LocalState == "" {
		return
	}
	warn := func(err error) {
		live.WriteLine("WARNING: the state is not in git yet: " + err.Error() + ". TowerCrane keeps its own copy and tries again on the next operation")
		log.Printf("local state: %s %s: %v", ws.Code.FullName, op.Application, err)
	}
	data, err := os.ReadFile(filepath.Join(ws.CodePath, filepath.FromSlash(ws.LocalState)))
	if errors.Is(err, fs.ErrNotExist) {
		return // nothing was ever applied
	}
	if err != nil {
		warn(err)
		return
	}
	c, hash := openStateCopy(ws.Code.FullName, ws.LocalState), hashOf(data)
	if ws.StateInGit != "" {
		c.know(ws.StateInGit) // what this operation started from
	}
	if ws.StateInGit == hash {
		c.meta.InGit = hash
	}
	c.know(hash)
	if err := c.write(data); err != nil {
		live.WriteLine("ERROR: TowerCrane could not keep its copy of the state: " + err.Error())
	}
	if c.meta.InGit == hash {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	link, merged, err := oh.proposeState(ctx, op, ws, data, c.meta.Proposed == hash)
	switch {
	case err != nil:
		warn(err)
	case merged:
		c.meta.InGit, c.meta.Proposed = hash, ""
		if err := c.saveMeta(); err != nil {
			warn(err)
			return
		}
		live.WriteLine("State committed to " + ws.Code.FullName + " " + link)
	default:
		c.meta.Proposed = hash
		if err := c.saveMeta(); err != nil {
			warn(err)
		}
		live.WriteLine("The state waits to be merged: " + link + ". Until then TowerCrane uses its own copy")
	}
}

// proposeState tries again once with a new token when GitHub denies it (see
// PRCommenter.comment).
func (oh *OperationHandler) proposeState(ctx context.Context, op *db.Operation, ws *appWorkspace, data []byte, proposed bool) (string, bool, error) {
	if ws.Code.InstallationID == 0 {
		return "", false, fmt.Errorf("%s is not connected through the GitHub App", ws.Code.FullName)
	}
	project := op.RepositoryID
	if p, err := manifest.FindProject(ws.Files); err == nil && p != nil {
		project = p.Metadata.Name
	}
	pr := statePR{
		Branch: "towercrane/state/" + notInBranch.ReplaceAllString(project, "-") + "/" + op.Application,
		// Its code is gone: the file must not come back if it went with it.
		OnlyUpdate: ws.Prune, Proposed: proposed,
		Path: ws.LocalState, Data: data, Title: "state: " + op.Application,
		Body: statePRBody(op, ws.Code.FullName, ws.CodeSHA, os.Getenv("FRONTEND_URL")),
	}
	try := func() (string, bool, error) {
		client, err := oh.gh.Client(ctx, ws.Code)
		if err != nil {
			return "", false, err
		}
		return pr.propose(ctx, client.Raw(), ws.Code)
	}
	link, merged, err := try()
	if isDenied(err) {
		oh.gh.Forget(ws.Code)
		if link, merged, err = try(); isDenied(err) {
			err = fmt.Errorf("the GitHub App needs \"Contents\" and \"Pull requests\": Read and write, accepted in the installation (%w)", err)
		}
	}
	return link, merged, err
}

// notInBranch is what a project's name may have and a branch's shouldn't.
var notInBranch = regexp.MustCompile(`[^A-Za-z0-9-]+`)

func isDenied(err error) bool { return githubStatus(err) == http.StatusForbidden }

func githubStatus(err error) int {
	var e *github.ErrorResponse
	if errors.As(err, &e) && e.Response != nil {
		return e.Response.StatusCode
	}
	return 0
}

// statePRBody never says anything of the state's content.
func statePRBody(op *db.Operation, repo, sha, frontend string) string {
	what := "applied"
	if op.Type == "destroy" {
		what = "destroyed"
	}
	if op.Type == "plan" {
		what = "keeps the state of"
	}
	body := fmt.Sprintf("TowerCrane %s `%s` (%s@%s). This is its state file: it only records what already exists, so merge it as it is.",
		what, op.Application, repo, short(sha))
	if frontend != "" {
		body += fmt.Sprintf("\n\n[Open the operation](%s/projects/%s/operations/%s)", strings.TrimRight(frontend, "/"),
			url.PathEscape(op.RepositoryID), url.PathEscape(op.ID))
	}
	return body
}

// statePR is a pull request with one state file.
type statePR struct {
	OnlyUpdate                bool // don't add the file if the default branch doesn't have it
	Proposed                  bool // its open pull request already has this content
	Branch, Path, Title, Body string
	Data                      []byte
}

// propose commits the file on its own branch, on top of the default one,
// and merges its pull request. merged is false when it has to wait (branch
// rules). Nothing is opened when the default branch already has the file.
func (s statePR) propose(ctx context.Context, gh *github.Client, repo *models.Repository) (link string, merged bool, err error) {
	owner, name, base := repo.Owner, repo.Name, repo.DefaultBranch
	if base == "" {
		base = "main"
	}
	open, _, err := gh.PullRequests.List(ctx, owner, name, &github.PullRequestListOptions{State: "open", Head: owner + ":" + s.Branch, Base: base})
	if err != nil {
		return "", false, err
	}
	if s.Proposed && len(open) > 0 {
		// Only try to merge it: a new commit would drop its approvals.
		merged := s.merge(ctx, gh, repo, open[0].GetNumber(), open[0].GetHead().GetSHA())
		return open[0].GetHTMLURL(), merged, nil
	}
	if s.OnlyUpdate {
		_, _, _, err := gh.Repositories.GetContents(ctx, owner, name, s.Path, &github.RepositoryContentGetOptions{Ref: base})
		if githubStatus(err) == http.StatusNotFound {
			return "(removed with its code)", true, nil
		}
		if err != nil {
			return "", false, err
		}
	}
	ref, _, err := gh.Git.GetRef(ctx, owner, name, "heads/"+base)
	if err != nil {
		return "", false, err
	}
	head, _, err := gh.Git.GetCommit(ctx, owner, name, ref.GetObject().GetSHA())
	if err != nil {
		return "", false, err
	}
	blob, _, err := gh.Git.CreateBlob(ctx, owner, name, &github.Blob{Encoding: github.String("base64"), Content: github.String(base64.StdEncoding.EncodeToString(s.Data))})
	if err != nil {
		return "", false, err
	}
	tree, _, err := gh.Git.CreateTree(ctx, owner, name, head.GetTree().GetSHA(), []*github.TreeEntry{
		{Path: github.String(path.Clean(s.Path)), Mode: github.String("100644"), Type: github.String("blob"), SHA: blob.SHA}})
	if err != nil {
		return "", false, err
	}
	if tree.GetSHA() == head.GetTree().GetSHA() {
		return "(already there)", true, nil
	}
	commit, _, err := gh.Git.CreateCommit(ctx, owner, name, &github.Commit{Message: &s.Title, Tree: tree, Parents: []*github.Commit{{SHA: head.SHA}}}, nil)
	if err != nil {
		return "", false, err
	}
	target := &github.Reference{Ref: github.String("refs/heads/" + s.Branch), Object: &github.GitObject{SHA: commit.SHA}}
	if _, _, err = gh.Git.UpdateRef(ctx, owner, name, target, true); githubStatus(err) == http.StatusNotFound || githubStatus(err) == http.StatusUnprocessableEntity {
		_, _, err = gh.Git.CreateRef(ctx, owner, name, target)
	}
	if err != nil {
		return "", false, err
	}

	var pr *github.PullRequest
	if len(open) > 0 {
		pr = open[0]
		_, _, err = gh.PullRequests.Edit(ctx, owner, name, pr.GetNumber(), &github.PullRequest{Body: &s.Body})
	} else {
		pr, _, err = gh.PullRequests.Create(ctx, owner, name, &github.NewPullRequest{Title: &s.Title, Head: &s.Branch, Base: &base, Body: &s.Body})
	}
	if err != nil {
		return "", false, err
	}
	link = pr.GetHTMLURL()
	return link, s.merge(ctx, gh, repo, pr.GetNumber(), commit.GetSHA()), nil
}

// mergeRetry is the wait between tries: GitHub works out whether a new pull
// request can be merged in the background.
var mergeRetry = 2 * time.Second

// merge uses whichever method the repository allows and deletes the branch.
// false: it can't be merged now (a review or a check is required).
func (s statePR) merge(ctx context.Context, gh *github.Client, repo *models.Repository, number int, sha string) bool {
	var last error
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(mergeRetry):
			}
		}
		for _, method := range []string{"squash", "merge", "rebase"} {
			res, _, err := gh.PullRequests.Merge(ctx, repo.Owner, repo.Name, number, "", &github.PullRequestOptions{CommitTitle: s.Title, SHA: sha, MergeMethod: method})
			if err == nil && res.GetMerged() {
				if _, err := gh.Git.DeleteRef(ctx, repo.Owner, repo.Name, "heads/"+s.Branch); err != nil {
					log.Printf("local state: %s: could not delete branch %s: %v", repo.FullName, s.Branch, err)
				}
				return true
			}
			last = err
		}
	}
	log.Printf("local state: %s#%d waits to be merged: %v", repo.FullName, number, last)
	return false
}
