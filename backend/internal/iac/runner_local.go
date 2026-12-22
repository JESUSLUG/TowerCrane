package iac

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// LocalRunner runs the engines as subprocesses of the TowerCrane server,
// directly in the repository clone. Use it for development; in production
// prefer the docker runner, which isolates each operation.
type LocalRunner struct {
	// BaseEnv is the environment every command starts from (the server's
	// minus its secrets); nil starts from an empty environment.
	BaseEnv func() []string
}

func (r *LocalRunner) Name() string { return "local" }

func (r *LocalRunner) Check(_ context.Context, binaries []string) error {
	s := &localSession{}
	for _, b := range binaries {
		bin := s.Binary(b)
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("%s is not installed on the TowerCrane server (looked for %q)", filepath.Base(bin), bin)
		}
	}
	return nil
}

func (r *LocalRunner) Open(_ context.Context, spec SessionSpec) (Session, error) {
	if _, err := os.Stat(spec.RepoPath); err != nil {
		return nil, fmt.Errorf("repository clone not found: %w", err)
	}
	var base []string
	if r.BaseEnv != nil {
		base = r.BaseEnv()
	}
	return &localSession{root: spec.RepoPath, base: base}, nil
}

type localSession struct {
	root string
	base []string
}

func (s *localSession) Root() string { return s.root }

func (s *localSession) Binary(name string) string {
	if v, ok := engineEnvOverride[name]; ok {
		if p := os.Getenv(v); p != "" {
			return p
		}
	}
	return name
}

// The local session works on the server's files directly.
func (s *localSession) PlanPath(hostFile string) string           { return hostFile }
func (s *localSession) Import(hostFile string) (string, error)    { return hostFile, nil }
func (s *localSession) Export(sessionPath, hostFile string) error { return nil }
func (s *localSession) ReadFile(p string) ([]byte, error)         { return os.ReadFile(p) }
func (s *localSession) SyncBack(string, string, []string) error   { return nil }
func (s *localSession) Close() error                              { return nil }

func (s *localSession) Run(_ context.Context, c Command, stdout, stderr io.Writer) error {
	cmd := exec.Command(c.Binary, c.Args...)
	cmd.Dir = c.Dir
	// Never inherit the server's environment: only base + the operation's.
	cmd.Env = append(append([]string{}, s.base...), c.Env...)
	return runLocal(cmd, stdout, stderr)
}

// runLocal runs cmd in its own process group with the run timeout: on
// timeout it asks nicely (tofu releases its state lock), then kills the
// whole group (the providers it started included).
func runLocal(cmd *exec.Cmd, stdout, stderr io.Writer) error {
	cmd.Stdout, cmd.Stderr = orDiscard(stdout), orDiscard(stderr)
	newProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	limit := RunTimeout()
	done := make(chan struct{})
	timedOut := make(chan struct{})
	go func() {
		select {
		case <-done:
			return
		case <-time.After(limit):
		}
		close(timedOut)
		stopProcessGroup(cmd, false)
		select {
		case <-done:
		case <-time.After(time.Minute):
			stopProcessGroup(cmd, true)
		}
	}()
	err := cmd.Wait()
	close(done)
	select {
	case <-timedOut:
		return timeoutError(filepath.Base(cmd.Path), limit)
	default:
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return &ExitError{Code: ee.ExitCode()}
	}
	return err
}

func timeoutError(bin string, limit time.Duration) error {
	return fmt.Errorf("%s took longer than %s and was stopped (TOWERCRANE_RUN_TIMEOUT)", bin, limit)
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
