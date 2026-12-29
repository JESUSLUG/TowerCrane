package iac

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Backend is where the code keeps the operation's state, as the engine
// resolved it at init (variables and Terragrunt's remote_state included).
type Backend struct {
	// Type is the backend type ("s3", "local", "cloud"...).
	Type string
	// Config are the backend's settings. They may hold credentials: never
	// log or store them whole.
	Config map[string]any
	// LocalPath is the state file of a local backend: relative to the
	// repository, or absolute when it is outside.
	LocalPath string
}

// terragruntCache is where Terragrunt runs the engine: a copy of the module
// next to the unit.
const terragruntCache = ".terragrunt-cache"

// Init runs init (once per session) and reads which backend the code uses.
func (e *Executor) Init() (*Backend, error) {
	if e.backend != nil {
		return e.backend, nil
	}
	if _, err := os.Stat(e.localWorkDir()); os.IsNotExist(err) {
		return nil, fmt.Errorf("working directory does not exist: %s", e.config.WorkingDir)
	}
	s, err := e.open()
	if err != nil {
		return nil, err
	}
	if out, err := e.init(s); err != nil {
		return nil, fmt.Errorf("Init failed: %s\nOutput: %s", err, out)
	}
	dir := e.workDir(s)
	if e.config.Terragrunt {
		if dir, err = e.terragruntDir(s); err != nil {
			return nil, err
		}
	}
	b, err := readBackend(s, dir)
	if err != nil {
		return nil, fmt.Errorf("could not read where the state is: %w", err)
	}
	if b.Type == "local" {
		if err := e.checkLocal(b); err != nil {
			return nil, err
		}
	}
	e.backend = b
	return b, nil
}

// terragruntDir is where Terragrunt runs the engine for the unit.
func (e *Executor) terragruntDir(s Session) (string, error) {
	var out, stderr bytes.Buffer
	err := s.Run(context.Background(), Command{
		Binary: e.binaryFor(s), Args: []string{"info", "print"}, Dir: e.workDir(s), Env: e.runEnv(s),
	}, &out, &stderr)
	if err != nil {
		return "", fmt.Errorf("terragrunt info print failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	var info struct {
		WorkingDir string `json:"working_dir"`
	}
	if err := json.Unmarshal(out.Bytes(), &info); err != nil || info.WorkingDir == "" {
		return "", errors.New("terragrunt info print did not say where it runs the engine")
	}
	return info.WorkingDir, nil
}

// readBackend reads what init left in dir/.terraform. No file: the code
// declares no backend, so the state is terraform.tfstate in dir.
func readBackend(s Session, dir string) (*Backend, error) {
	data, err := s.ReadFile(path.Join(dir, ".terraform", "terraform.tfstate"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var doc struct {
		Backend *struct {
			Type   string         `json:"type"`
			Config map[string]any `json:"config"`
		} `json:"backend"`
	}
	if err == nil {
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
	}
	b := &Backend{Type: "local"}
	if doc.Backend != nil && doc.Backend.Type != "" {
		b.Type, b.Config = doc.Backend.Type, doc.Backend.Config
	}
	if b.Type != "local" {
		return b, nil
	}
	b.LocalPath, _ = b.Config["path"].(string)
	if b.LocalPath == "" {
		b.LocalPath = "terraform.tfstate"
	}
	if !path.IsAbs(b.LocalPath) {
		b.LocalPath = path.Join(dir, b.LocalPath)
	}
	if rel, err := filepath.Rel(s.Root(), b.LocalPath); err == nil && filepath.IsLocal(rel) {
		b.LocalPath = filepath.ToSlash(rel)
	}
	return b, nil
}

// checkLocal refuses a local state TowerCrane could not keep between
// operations: the next one would start from an empty state.
func (e *Executor) checkLocal(b *Backend) error {
	inCache := strings.Contains("/"+b.LocalPath, "/"+terragruntCache+"/")
	switch {
	case e.config.Runner.Name() != "local" && (path.IsAbs(b.LocalPath) || inCache):
		return fmt.Errorf("Blocked: the local state would be lost after the operation (%s). "+
			"Use a remote backend, or a path inside the repository (outside %s)", b.LocalPath, terragruntCache)
	case !path.IsAbs(b.LocalPath) && !inCache && !strings.HasSuffix(b.LocalPath, ".tfstate"):
		return fmt.Errorf("Blocked: the local state is %s, and TowerCrane only keeps files that end in .tfstate between operations", b.LocalPath)
	}
	return nil
}

// forgetBackend removes what a previous init recorded in the server's clone
// (local runner): the engine keeps it when the code stops declaring a
// backend, and it may belong to another group's instance.
func forgetBackend(workDir string) {
	_ = filepath.WalkDir(workDir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.IsDir() && (d.Name() == "providers" || d.Name() == "modules") && filepath.Base(filepath.Dir(p)) == ".terraform":
			return filepath.SkipDir
		case !d.IsDir() && d.Name() == "terraform.tfstate" && filepath.Base(filepath.Dir(p)) == ".terraform":
			_ = os.Remove(p)
		}
		return nil
	})
}

// syncLocalState brings a local state kept outside the working directory's
// default place (backend "local" { path = ... }) back to the server.
func (e *Executor) syncLocalState(s Session) error {
	b := e.backend
	if b == nil || b.Type != "local" || path.IsAbs(b.LocalPath) || s.Root() == e.config.RepoPath {
		return nil
	}
	dir, name := path.Split(b.LocalPath)
	if path.Clean(dir) == path.Clean(e.config.WorkingDir) && name == "terraform.tfstate" {
		return nil // one of stateFiles
	}
	hostDir := filepath.Join(e.config.RepoPath, filepath.FromSlash(dir))
	if err := NoLinks(e.config.RepoPath, dir); err != nil {
		return err
	}
	return s.SyncBack(path.Join(s.Root(), dir), hostDir, []string{name, name + ".backup"})
}

// NoLinks refuses a directory of the clone reached through a symbolic link:
// the repository could point it anywhere on the server.
func NoLinks(root, dir string) error {
	p := root
	for _, part := range strings.Split(path.Clean(dir), "/") {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write the state through a link: %s", dir)
		}
	}
	return nil
}
