package api

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/git"
	"github.com/JESUSLUG/TowerCrane/backend/internal/githubapp"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@test.invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func put(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeGitHub is the part of GitHub's API a state pull request uses, on top of
// a real repository: merging commits the file there.
type fakeGitHub struct {
	t                            *testing.T
	origin                       string
	canWrite, canMerge           bool
	tokens, commits, opened, del int
	pending, path, branch        string
	open                         bool
}

func (f *fakeGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := http.StatusOK, "{}"
	var in map[string]any
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&in)
	}
	p := strings.TrimPrefix(r.URL.Path, "/repos/acme/infra")
	switch {
	case strings.HasSuffix(p, "/access_tokens"):
		f.tokens++
		status, body = http.StatusCreated, fmt.Sprintf(`{"token":"t%d","expires_at":%q}`, f.tokens, time.Now().Add(time.Hour).Format(time.RFC3339))
	case r.Method != http.MethodGet && !f.canWrite:
		status, body = http.StatusForbidden, `{"message":"Resource not accessible by integration"}`
	case p == "/git/ref/heads/main":
		body = `{"object":{"sha":"base"}}`
	case p == "/git/commits/base":
		body = `{"sha":"base","tree":{"sha":"tree0"}}`
	case p == "/git/blobs":
		data, _ := base64.StdEncoding.DecodeString(in["content"].(string))
		f.pending, body = string(data), `{"sha":"blob1"}`
	case p == "/git/trees":
		f.path, body = in["tree"].([]any)[0].(map[string]any)["path"].(string), `{"sha":"tree1"}`
	case p == "/git/commits":
		f.commits++
		body = `{"sha":"commit1"}`
	case strings.HasPrefix(p, "/git/refs/heads/") && r.Method == http.MethodPatch:
		status, body = http.StatusUnprocessableEntity, `{"message":"Reference does not exist"}`
	case p == "/git/refs":
		f.branch = in["ref"].(string)
	case strings.HasPrefix(p, "/git/refs/heads/") && r.Method == http.MethodDelete:
		f.del++
		status, body = http.StatusNoContent, ""
	case p == "/pulls" && r.Method == http.MethodGet:
		body = "[]"
		if f.open {
			body = `[{"number":5,"html_url":"https://github.com/acme/infra/pull/5","head":{"sha":"commit1"}}]`
		}
	case p == "/pulls":
		f.opened++
		f.open = true
		body = `{"number":5,"html_url":"https://github.com/acme/infra/pull/5"}`
	case p == "/pulls/5/merge":
		if !f.canMerge {
			status, body = http.StatusMethodNotAllowed, `{"message":"At least 1 approving review is required"}`
			break
		}
		put(f.t, filepath.Join(f.origin, f.path), f.pending)
		gitIn(f.t, f.origin, "add", "-A")
		gitIn(f.t, f.origin, "commit", "-qm", "state")
		f.open, body = false, `{"merged":true}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestCommitLocalState(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_ID", "1")
	t.Setenv("GITHUB_APP_SLUG", "tc")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	t.Setenv("WORKSPACE_DIR", t.TempDir())
	oldWait := mergeRetry
	mergeRetry = 0
	defer func() { mergeRetry = oldWait }()

	origin, clone := t.TempDir(), filepath.Join(t.TempDir(), "infra")
	gitIn(t, origin, "init", "-q", "-b", "main")
	put(t, filepath.Join(origin, "ecr/main.tf"), "# code")
	gitIn(t, origin, "add", "-A")
	gitIn(t, origin, "commit", "-qm", "code")
	gitIn(t, origin, "clone", "-q", origin, clone)

	f := &fakeGitHub{t: t, origin: origin, canMerge: true}
	old := http.DefaultTransport
	http.DefaultTransport = f
	defer func() { http.DefaultTransport = old }()
	app, err := githubapp.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	oh := &OperationHandler{gh: NewGitHubAccess(app, nil)}
	repo := &models.Repository{Owner: "acme", Name: "infra", FullName: "acme/infra", DefaultBranch: "main", InstallationID: 7}
	const file = "ecr/terraform.tfstate"
	project := func(extra string) map[string]string {
		return map[string]string{"project.yaml": "apiVersion: towercrane.io/v1alpha1\nkind: Project\nmetadata:\n  name: platform\nspec:\n  description: x\n" + extra}
	}
	state := func(serial int, lineage string) string {
		return fmt.Sprintf(`{"serial":%d,"lineage":%q}`, serial, lineage)
	}
	// open updates the clone like EnsureWorkspace and restores the state.
	open := func(extra string) *appWorkspace {
		t.Helper()
		gitIn(t, clone, "fetch", "-q", "origin")
		gitIn(t, clone, "reset", "-q", "--hard", "origin/main")
		ws := &appWorkspace{App: &manifest.Application{Spec: manifest.Spec{Source: manifest.Source{Path: "ecr"}}},
			Code: repo, CodePath: clone, CodeSHA: gitIn(t, clone, "rev-parse", "HEAD"), Files: project(extra)}
		ws.ConfigSHA = ws.CodeSHA
		if err := restoreStates(ws); err != nil {
			t.Fatal(err)
		}
		ws.LocalState = file // what checkState finds
		if tracked, _ := git.IsTracked(clone, file); tracked {
			data, err := git.FileAt(clone, "HEAD", file)
			if err != nil {
				t.Fatal(err)
			}
			ws.StateInGit = hashOf(data)
		}
		return ws
	}
	// apply runs an operation that leaves the given state.
	apply := func(ws *appWorkspace, content string) string {
		t.Helper()
		if content != "" {
			put(t, filepath.Join(clone, file), content)
		}
		live := &liveLog{}
		oh.keepState(&db.Operation{ID: "op", RepositoryID: "proj", Type: "apply", Application: "ecr@qa"}, ws, live)
		return live.String()
	}
	inClone := func(want, when string) {
		t.Helper()
		got, _ := os.ReadFile(filepath.Join(clone, file))
		if string(got) != want {
			t.Fatalf("%s: clone has %s, want %s", when, got, want)
		}
	}
	const on = "  commitLocalState: true\n"

	// Off (the default): nothing is kept or proposed.
	apply(open(""), state(1, "a"))
	if f.tokens != 0 {
		t.Fatal("talked to GitHub with the option off")
	}
	os.Remove(filepath.Join(clone, file))

	// The App can't write yet: a warning, and the copy survives the clone.
	if log := apply(open(on), state(1, "a")); !strings.Contains(log, "Read and write") || f.tokens != 2 {
		t.Fatalf("without permission: tokens=%d log=%s", f.tokens, log)
	}
	os.Remove(filepath.Join(clone, file))
	ws := open(on)
	inClone(state(1, "a"), "restored")

	// With it, the next operation commits what was pending.
	f.canWrite = true
	if log := apply(ws, ""); !strings.Contains(log, "State committed to acme/infra https://github.com/acme/infra/pull/5") {
		t.Fatalf("log = %s", log)
	}
	if f.branch != "refs/heads/towercrane/state/platform/ecr@qa" || f.del != 1 {
		t.Fatalf("branch = %s, deleted %d", f.branch, f.del)
	}
	before := ws.CodeSHA
	ws = open(on)
	inClone(state(1, "a"), "merged")
	if why := changedSincePlan(ws, clone, before, before); why != "" {
		t.Fatalf("TowerCrane's own commit must not count as a change: %s", why)
	}
	if apply(ws, ""); f.commits != 1 {
		t.Fatalf("no change, yet %d commits", f.commits)
	}

	// A review is required: git stays behind and TowerCrane's copy is used.
	// Later operations only try to merge the same commit.
	f.canMerge = false
	if log := apply(ws, state(2, "a")); !strings.Contains(log, "waits to be merged") {
		t.Fatalf("log = %s", log)
	}
	ws = open(on)
	inClone(state(2, "a"), "while the pull request waits")
	if apply(ws, ""); f.commits != 2 || f.opened != 2 {
		t.Fatalf("commits=%d opened=%d, want the same pull request untouched", f.commits, f.opened)
	}
	f.canMerge = true
	apply(open(on), "")
	ws = open(on)
	if len(ws.StateConflicts) != 0 || f.commits != 2 {
		t.Fatalf("after the merge: conflicts=%v commits=%d", ws.StateConflicts, f.commits)
	}

	// Someone applied outside TowerCrane and committed the newer state.
	commit := func(content string) {
		t.Helper()
		put(t, filepath.Join(origin, file), content)
		gitIn(t, origin, "commit", "-qam", "by hand")
	}
	commit(state(3, "a"))
	open(on)
	inClone(state(3, "a"), "newer in git")

	// Another state altogether: stop, unless an admin takes it.
	commit(state(9, "b"))
	ws = open(on)
	op := &db.Operation{ID: "op"}
	live := &liveLog{}
	if err := checkCommittedState(op, ws, file, live); err == nil || !strings.Contains(err.Error(), "changed separately") {
		t.Fatalf("conflict: %v", err)
	}
	op.Emergency = true
	if err := checkCommittedState(op, ws, file, live); err != nil {
		t.Fatal(err)
	}
	ws = open(on)
	if len(ws.StateConflicts) != 0 {
		t.Fatal("the emergency didn't settle the conflict")
	}
	inClone(state(9, "b"), "taken from git")

	// Code next to a state is a change.
	before = ws.CodeSHA
	put(t, filepath.Join(origin, "ecr/main.tf"), "# new code")
	commit(state(10, "b"))
	if ws = open(on); changedSincePlan(ws, clone, before, before) == "" {
		t.Fatal("missed a code change")
	}
	if got := withoutState([]string{file, "ecr/main.tf", "a.tfstate.backup"}); len(got) != 1 || got[0] != "ecr/main.tf" {
		t.Fatalf("withoutState = %v", got)
	}
}

func TestCommitLocalStateManifest(t *testing.T) {
	head := "apiVersion: towercrane.io/v1alpha1\nkind: Project\nmetadata:\n  name: p\nspec:\n"
	for body, want := range map[string]bool{"  description: x\n": false, "  commitLocalState: false\n": false, "  commitLocalState: true\n": true} {
		p, err := manifest.FindProject(map[string]string{"project.yaml": head + body})
		if err != nil || p.Spec.CommitLocalState != want {
			t.Fatalf("%q: %v %v", body, p, err)
		}
	}
	if _, err := manifest.FindProject(map[string]string{"project.yaml": head + "  commitLocalState: maybe\n"}); err == nil {
		t.Fatal("accepted a value that isn't true or false")
	}
}
