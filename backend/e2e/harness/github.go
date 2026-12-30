package harness

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
)

// gitHub answers the calls TowerCrane makes to api.github.com from the git
// repositories in dir (<dir>/<owner>/<name>), so nothing leaves the machine
// and no token is needed. Any other host goes through next.
type gitHub struct {
	dir  string
	next http.RoundTripper
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

func (g *gitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		return g.next.RoundTrip(r)
	}
	status, body := g.answer(r)
	b, raw := body.([]byte)
	if !raw {
		b, _ = json.Marshal(body)
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
}

type object = map[string]any

func (g *gitHub) answer(r *http.Request) (int, any) {
	notFound := object{"message": "Not Found"}
	parts := strings.SplitN(strings.Trim(r.URL.Path, "/"), "/", 4) // repos/<owner>/<name>/<rest>
	if r.Method != http.MethodGet || len(parts) < 4 || parts[0] != "repos" {
		return http.StatusNotFound, notFound
	}
	dir := filepath.Join(g.dir, parts[1], parts[2])
	what, arg, _ := strings.Cut(parts[3], "/")
	switch what {
	case "branches":
		if sha, err := git(dir, "rev-parse", "refs/heads/"+arg); err == nil {
			return http.StatusOK, object{"name": arg, "commit": object{"sha": strings.TrimSpace(sha)}}
		}
	case "git":
		kind, sha, _ := strings.Cut(arg, "/")
		if kind == "blobs" {
			if out, err := git(dir, "cat-file", "blob", sha); err == nil {
				return http.StatusOK, []byte(out)
			}
		}
		if kind == "trees" {
			out, err := git(dir, "ls-tree", "-r", "-z", sha)
			if err != nil {
				break
			}
			entries := []object{}
			for _, line := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
				meta, path, _ := strings.Cut(line, "\t") // <mode> <type> <sha>\t<path>
				if f := strings.Fields(meta); len(f) == 3 {
					entries = append(entries, object{"path": path, "mode": f[0], "type": f[1], "sha": f[2]})
				}
			}
			return http.StatusOK, object{"sha": sha, "tree": entries}
		}
	case "compare":
		out, err := git(dir, "diff", "--name-only", "--no-renames", "-z", arg)
		if err != nil {
			break
		}
		files := []object{}
		for _, f := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
			if f != "" {
				files = append(files, object{"filename": f})
			}
		}
		return http.StatusOK, object{"files": files}
	case "contents":
		ref := r.URL.Query().Get("ref")
		if ref == "" {
			ref = "main"
		}
		if out, err := git(dir, "cat-file", "blob", ref+":"+arg); err == nil {
			return http.StatusOK, object{"type": "file", "path": arg, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(out))}
		}
	}
	return http.StatusNotFound, notFound
}
