package iac

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// A Runner is where TowerCrane runs the IaC engines (tofu,
// terragrunt) on a repository's code.
//
// The only one is LocalRunner: subprocesses of the TowerCrane server, with a
// stripped environment but no isolation. A runner that works somewhere else
// (on a copy of the repository) would implement this too.
type Runner interface {
	Name() string
	// Check reports a clear error when the runner can't run these engine
	// binaries (not installed...).
	Check(ctx context.Context, binaries []string) error
	// Open starts a session for one operation, on the repository cloned at
	// spec.RepoPath. Close it when the operation is done.
	Open(ctx context.Context, spec SessionSpec) (Session, error)
}

// SessionSpec describes one operation's session.
type SessionSpec struct {
	// RepoPath is the clone of the code repository on the server.
	RepoPath string
	// ID names the session (an operation ID).
	ID string
}

// A Session runs the commands of one operation (init, plan, show, apply...)
// on one copy of the repository, so what one command leaves (.terraform,
// a saved plan) is there for the next.
type Session interface {
	// Root is where the repository is inside the session.
	Root() string
	// Binary resolves an engine name ("tofu", "terragrunt"...)
	// to what the session runs.
	Binary(name string) string
	// Run runs one command. A non-zero exit is an *ExitError.
	Run(ctx context.Context, cmd Command, stdout, stderr io.Writer) error
	// PlanPath is where a plan saved as hostFile is written inside the
	// session; Export copies it back.
	PlanPath(hostFile string) string
	// Import makes a server file (a saved plan) available in the session
	// and returns its path there.
	Import(hostFile string) (string, error)
	// Export copies a file the session produced to the server.
	Export(sessionPath, hostFile string) error
	// ReadFile reads a file of the session (fs.ErrNotExist when missing).
	ReadFile(sessionPath string) ([]byte, error)
	// SyncBack copies these files or directories (local state, the
	// providers lock file) from sessionDir back to hostDir, the working
	// directory in the server's clone, which keeps them between operations.
	// Missing ones are skipped.
	SyncBack(sessionDir, hostDir string, names []string) error
	// Close ends the session.
	Close() error
}

// Command is one engine invocation.
type Command struct {
	Binary string
	Args   []string
	// Dir is the working directory, inside the session.
	Dir string
	// Env is the operation's environment (cloud credentials, TF_VAR_*,
	// TOWERCRANE_*). Runners add only what they need to run the binary.
	Env []string
}

// ExitError is a command that ran and exited with a non-zero status.
type ExitError struct {
	Code int
	// Reason explains an exit the command didn't choose (killed...).
	Reason string
}

func (e *ExitError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("exit status %d: %s", e.Code, e.Reason)
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

// exitCode returns the exit status of a command that ran, and whether err
// is such an exit (false for errors that kept it from running).
func exitCode(err error) (int, bool) {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code, true
	}
	return 0, false
}

// NewRunnerFromEnv builds the runner. baseEnv is the environment it starts
// from: the server's, minus every secret (see cloud.BaseEnv).
// TOWERCRANE_RUNNER may only be "local" (or unset): with anything else the
// server must not start, since whoever set it expects isolated runs.
func NewRunnerFromEnv(baseEnv func() []string) (Runner, error) {
	if _, err := EnginesFromEnv(); err != nil {
		return nil, err
	}
	switch kind := strings.ToLower(envOr("TOWERCRANE_RUNNER", "local")); kind {
	case "local":
		return &LocalRunner{BaseEnv: baseEnv}, nil
	default:
		return nil, fmt.Errorf("TOWERCRANE_RUNNER=%q: \"local\" is the only runner, and it doesn't isolate operations; remove the variable (see docs/RUNNER.md)", kind)
	}
}

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

// engineEnvOverride: binary paths for installs outside PATH (local runner).
var engineEnvOverride = map[string]string{
	"tofu":       "TOWERCRANE_TOFU_BIN",
	"terraform":  "TOWERCRANE_TERRAFORM_BIN",
	"terragrunt": "TOWERCRANE_TERRAGRUNT_BIN",
}
