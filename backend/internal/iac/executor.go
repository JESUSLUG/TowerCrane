package iac

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type ExecutorConfig struct {
	RepoPath    string // Path to cloned repository (on the server)
	Environment string // dev, prod, etc
	WorkingDir  string // Subdirectory within repo (e.g., "environments/dev")
	// TargetAddresses restricts plan/apply/destroy to these OpenTofu resource
	// addresses via `-target`, when non-empty. General-purpose scoping
	// primitive; not used by the policy, which checks the whole plan instead
	// (see internal/tfmap.PlanGate).
	TargetAddresses []string
	// PlanFile is where Plan saves the binary plan on the server (outside
	// the repository clone, so it survives workspace resets) for ApplyPlan
	// to apply later.
	PlanFile string
	// Env is the operation's environment: cloud credentials, TF_VAR_*,
	// TOWERCRANE_*. The server's own environment is never inherited (the
	// runner adds only what it needs).
	Env []string
	// Engine is "opentofu" (default) or another enabled one.
	Engine string
	// Terragrunt runs the engine through Terragrunt (the working directory
	// is a Terragrunt unit).
	Terragrunt bool
	// BackendConfig fills in the backend the code declares ("key=value",
	// passed to init as -backend-config): the manifest's spec.state.
	BackendConfig []string
	// Log, when set, receives every command line and its output (stdout and
	// stderr) as it runs, so the UI can show live logs.
	Log io.Writer
	// Runner is where the commands run (nil: a local runner with an empty
	// base environment). See runner.go.
	Runner Runner
	// ID names the session (an operation ID).
	ID string
	// DestroyPlan makes Plan a destroy plan (plan -destroy): applying it
	// with ApplyPlan removes everything in the state.
	DestroyPlan bool
}

// Executor runs one operation's engine commands in one runner session,
// opened on first use. Call Close when the operation is done.
type Executor struct {
	config ExecutorConfig

	mu          sync.Mutex
	session     Session
	initialized bool
}

type PlanResult struct {
	// HasChanges is false when tofu reported "No changes".
	HasChanges bool
	Output     string
	Changes    []string // List of resources that will change
	HasError   bool
	Error      string
}

type ApplyResult struct {
	Output           string
	Error            string
	Changed          bool
	AppliedResources []string
}

type DestroyResult struct {
	Output string
	Error  string
}

func NewExecutor(config ExecutorConfig) *Executor {
	if config.Runner == nil {
		config.Runner = &LocalRunner{}
	}
	return &Executor{config: config}
}

// engineName is the engine binary's name.
func (e *Executor) engineName() string {
	if e.config.Engine == "terraform" {
		return "terraform"
	}
	return "tofu"
}

// binaries are the ones the operation needs.
func (e *Executor) binaries() []string {
	bins := []string{e.engineName()}
	if e.config.Terragrunt {
		bins = append(bins, "terragrunt")
	}
	return bins
}

// CheckBinaries reports a clear error when this TowerCrane doesn't offer the
// required engines, or the runner can't run them.
func (e *Executor) CheckBinaries() error {
	if err := checkEnabled(e.binaries()); err != nil {
		return err
	}
	return e.config.Runner.Check(context.Background(), e.binaries())
}

// open starts the session on first use.
func (e *Executor) open() (Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session != nil {
		return e.session, nil
	}
	if err := checkEnabled(e.binaries()); err != nil {
		return nil, err
	}
	s, err := e.config.Runner.Open(context.Background(), SessionSpec{RepoPath: e.config.RepoPath, ID: e.config.ID})
	if err != nil {
		return nil, err
	}
	if e.config.Log != nil && e.config.Runner.Name() != "local" {
		fmt.Fprintf(e.config.Log, "Running in an isolated %s sandbox\n", e.config.Runner.Name())
	}
	e.session = s
	return s, nil
}

// Close ends the session (a sandbox container is removed with everything
// in it). Safe to call more than once, or without a session.
func (e *Executor) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session == nil {
		return nil
	}
	err := e.session.Close()
	e.session = nil
	e.initialized = false
	return err
}

func (e *Executor) workDir(s Session) string {
	if e.config.WorkingDir != "" {
		return path.Join(s.Root(), e.config.WorkingDir)
	}
	return s.Root()
}

// run runs the engine (or Terragrunt) with args in the working directory,
// copying its output to stdout/stderr and to the live log.
func (e *Executor) run(s Session, stdout, stderr io.Writer, args ...string) error {
	bin, env := e.binaryFor(s), e.runEnv(s)
	stdout, stderr = orDiscard(stdout), orDiscard(stderr)
	if e.config.Log != nil {
		// stdout and stderr are copied from two goroutines.
		log := &lockedWriter{w: e.config.Log}
		fmt.Fprintf(log, "\n$ %s %s\n", path.Base(bin), strings.Join(args, " "))
		same := stdout == stderr
		stdout = io.MultiWriter(stdout, log)
		if same {
			stderr = stdout
		} else {
			stderr = io.MultiWriter(stderr, log)
		}
	}
	return s.Run(context.Background(), Command{Binary: bin, Args: args, Dir: e.workDir(s), Env: env}, stdout, stderr)
}

// init runs `init` once per session.
func (e *Executor) init(s Session) (string, error) {
	if e.initialized {
		return "", nil
	}
	var out bytes.Buffer
	args := []string{"init", "-input=false", "-no-color"}
	if len(e.config.BackendConfig) > 0 {
		// -reconfigure: the local runner's clone keeps .terraform between
		// operations, and another group's instance may have initialized it
		// with other settings. It never migrates state (TowerCrane refuses a
		// changed state location before getting here).
		args = append(args, "-reconfigure")
		for _, kv := range e.config.BackendConfig {
			args = append(args, "-backend-config="+kv)
		}
	}
	if err := e.run(s, &out, &out, args...); err != nil {
		return out.String(), err
	}
	e.initialized = true
	return out.String(), nil
}

// stateFiles are what an apply or destroy may leave in the working
// directory that must outlive the operation: local state and the providers
// lock file. The server's clone keeps them (git clean skips them); a sandbox
// sends them back (Session.SyncBack). Remote state needs none of this.
var stateFiles = []string{"terraform.tfstate", "terraform.tfstate.backup", "terraform.tfstate.d", ".terraform.lock.hcl"}

// syncState brings the working directory's state back to the server after
// an apply or destroy, whether it succeeded or not (a failed apply may have
// changed some resources already).
func (e *Executor) syncState(s Session) error {
	if err := s.SyncBack(e.workDir(s), e.localWorkDir(), stateFiles); err != nil {
		if e.config.Log != nil {
			fmt.Fprintf(e.config.Log, "\nERROR: the local state could not be saved back to TowerCrane: %v\n", err)
		}
		return err
	}
	return nil
}

// RunTimeout is how long one tofu/terragrunt command may run:
// TOWERCRANE_RUN_TIMEOUT (a Go duration such as 90m), 2 hours by default.
func RunTimeout() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("TOWERCRANE_RUN_TIMEOUT")); err == nil && d > 0 {
		return d
	}
	return 2 * time.Hour
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// targetArgs builds `-target=<address>` flags for every configured
// TargetAddresses entry, restricting the operation to just those resources.
func (e *Executor) targetArgs() []string {
	args := make([]string, 0, len(e.config.TargetAddresses))
	for _, addr := range e.config.TargetAddresses {
		args = append(args, "-target="+addr)
	}
	return args
}

// Plan runs init and plan, and saves the plan to PlanFile on the server.
func (e *Executor) Plan() (*PlanResult, error) {
	if _, err := os.Stat(e.localWorkDir()); os.IsNotExist(err) {
		return nil, fmt.Errorf("working directory does not exist: %s", e.config.WorkingDir)
	}
	s, err := e.open()
	if err != nil {
		return nil, err
	}
	result := &PlanResult{}
	if out, err := e.init(s); err != nil {
		result.HasError = true
		result.Error = fmt.Sprintf("Init failed: %s\nOutput: %s", err.Error(), out)
		return result, nil
	}

	// -detailed-exitcode: 0 = no changes, 2 = changes.
	hostPlan := e.config.PlanFile
	planFile := "tfplan"
	if hostPlan != "" {
		planFile = s.PlanPath(hostPlan)
	}
	var planOutput, planErr bytes.Buffer
	args := []string{"plan", "-input=false", "-no-color", "-detailed-exitcode", "-out=" + planFile}
	if e.config.DestroyPlan {
		args = append(args, "-destroy")
	}
	err = e.run(s, &planOutput, &planErr, append(args, e.targetArgs()...)...)
	if code, ok := exitCode(err); ok && code == 2 {
		result.HasChanges = true
		err = nil
	}
	if err != nil {
		result.HasError = true
		result.Error = fmt.Sprintf("Plan failed: %s\nStderr: %s", err.Error(), planErr.String())
		return result, nil
	}
	if hostPlan != "" {
		if err := s.Export(planFile, hostPlan); err != nil {
			return nil, err
		}
	}
	result.Output = planOutput.String()
	result.Changes = e.parseChanges(result.Output)
	return result, nil
}

// localWorkDir is the working directory in the server's clone (to check it
// exists before starting a session).
func (e *Executor) localWorkDir() string {
	if e.config.WorkingDir != "" {
		return path.Join(e.config.RepoPath, e.config.WorkingDir)
	}
	return e.config.RepoPath
}

// ApplyPlan applies exactly the saved plan in planFile (what an approver
// confirmed). tofu refuses it if the state changed since it was created.
func (e *Executor) ApplyPlan(planFile string) (*ApplyResult, error) {
	if _, err := os.Stat(planFile); err != nil {
		return nil, fmt.Errorf("saved plan not found (%v); run a new plan", err)
	}
	s, err := e.open()
	if err != nil {
		return nil, err
	}
	inSession, err := s.Import(planFile)
	if err != nil {
		return nil, err
	}
	result := &ApplyResult{}
	if out, err := e.init(s); err != nil {
		result.Error = fmt.Sprintf("Init failed: %s\n%s", err, out)
		return result, nil
	}
	var out, stderr bytes.Buffer
	runErr := e.run(s, &out, &stderr, "apply", "-input=false", "-no-color", "-auto-approve", inSession)
	syncErr := e.syncState(s)
	result.Output = out.String()
	if runErr != nil {
		result.Error = fmt.Sprintf("Apply failed: %s\nStderr: %s", runErr.Error(), stderr.String())
		return result, nil
	}
	if syncErr != nil {
		result.Error = "Applied, but the local state could not be saved back: " + syncErr.Error()
		return result, nil
	}
	result.Changed = strings.Contains(result.Output, "Apply complete")
	result.AppliedResources = e.parseAppliedResources(result.Output)
	return result, nil
}

// Destroy runs destroy.
func (e *Executor) Destroy() (*DestroyResult, error) {
	if _, err := os.Stat(e.localWorkDir()); os.IsNotExist(err) {
		return nil, fmt.Errorf("working directory does not exist: %s", e.config.WorkingDir)
	}
	s, err := e.open()
	if err != nil {
		return nil, err
	}
	result := &DestroyResult{}
	// The local runner reuses the clone's .terraform; a sandbox starts
	// empty and needs init first (the engines' own destroy doesn't init).
	if s.Root() != e.config.RepoPath {
		if out, err := e.init(s); err != nil {
			result.Error = fmt.Sprintf("Init failed: %s\n%s", err, out)
			return result, nil
		}
	}
	var out, stderr bytes.Buffer
	runErr := e.run(s, &out, &stderr, append([]string{"destroy", "-input=false", "-no-color", "-auto-approve"}, e.targetArgs()...)...)
	syncErr := e.syncState(s)
	result.Output = out.String()
	if runErr != nil {
		result.Error = fmt.Sprintf("Destroy failed: %s\nStderr: %s", runErr.Error(), stderr.String())
		return result, nil
	}
	if syncErr != nil {
		result.Error = "Destroyed, but the local state could not be saved back: " + syncErr.Error()
	}
	return result, nil
}

// parseChanges extracts resource changes from the plan output
func (e *Executor) parseChanges(output string) []string {
	var changes []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		// OpenTofu plan output shows changes with # prefix
		if strings.HasPrefix(line, "#") || strings.Contains(line, "will be") {
			changes = append(changes, line)
		}
	}
	return changes
}

// parseAppliedResources extracts applied resources from apply output
func (e *Executor) parseAppliedResources(output string) []string {
	var resources []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, ": Creating") || strings.Contains(line, ": Modifying") {
			resources = append(resources, line)
		}
	}
	return resources
}

// PlannedChange is one resource change in a saved plan.
type PlannedChange struct {
	Address string   `json:"address"`
	Mode    string   `json:"mode"` // managed or data
	Actions []string `json:"actions"`
	// Before/After are the resource's values (nil when it doesn't exist on
	// that side); AfterUnknown marks values only known after apply.
	Before, After, AfterUnknown any `json:"-"`
	// ConfigKeys are the top-level attributes and nested blocks the code
	// sets for this resource (from the plan's configuration): everything
	// else is computed by the provider.
	ConfigKeys []string `json:"-"`
}

// planModule is a module of the plan JSON's configuration section.
type planModule struct {
	Resources []struct {
		Mode        string                     `json:"mode"`
		Type        string                     `json:"type"`
		Name        string                     `json:"name"`
		Expressions map[string]json.RawMessage `json:"expressions"`
	} `json:"resources"`
	ModuleCalls map[string]struct {
		Module planModule `json:"module"`
	} `json:"module_calls"`
}

// configKeys indexes the attributes each resource of the configuration sets,
// by "<module path without instance keys>|<mode>.<type>.<name>".
func configKeys(m planModule, prefix string, out map[string][]string) {
	for _, r := range m.Resources {
		keys := make([]string, 0, len(r.Expressions))
		for k := range r.Expressions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out[prefix+"|"+r.Mode+"."+r.Type+"."+r.Name] = keys
	}
	for name, call := range m.ModuleCalls {
		p := "module." + name
		if prefix != "" {
			p = prefix + "." + p
		}
		configKeys(call.Module, p, out)
	}
}

var moduleKeyRe = regexp.MustCompile(`\[[^\]]*\]`)

// ShowPlan reads a saved plan with `tofu show -json` and returns its
// resource changes. It needs the providers the plan was made with: in a new
// session it runs init first.
func (e *Executor) ShowPlan(planFile string) ([]PlannedChange, error) {
	s, err := e.open()
	if err != nil {
		return nil, err
	}
	inSession, err := s.Import(planFile)
	if err != nil {
		return nil, err
	}
	if s.Root() != e.config.RepoPath {
		if out, err := e.init(s); err != nil {
			return nil, fmt.Errorf("init before reading the plan failed: %w (%s)", err, strings.TrimSpace(out))
		}
	}
	var out, stderr bytes.Buffer
	// Not copied to the live log: it is TowerCrane's own check, and the JSON is long.
	err = s.Run(context.Background(), Command{
		Binary: e.binaryFor(s), Args: []string{"show", "-json", "-no-color", inSession},
		Dir: e.workDir(s), Env: e.runEnv(s),
	}, &out, &stderr)
	if err != nil {
		return nil, fmt.Errorf("tofu show failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return parsePlanJSON(out.Bytes())
}

// parsePlanJSON reads the resource changes of `tofu show -json`.
func parsePlanJSON(data []byte) ([]PlannedChange, error) {
	var doc struct {
		ResourceChanges []struct {
			Address       string `json:"address"`
			ModuleAddress string `json:"module_address"`
			Mode          string `json:"mode"`
			Type          string `json:"type"`
			Name          string `json:"name"`
			Change        struct {
				Actions      []string `json:"actions"`
				Before       any      `json:"before"`
				After        any      `json:"after"`
				AfterUnknown any      `json:"after_unknown"`
			} `json:"change"`
		} `json:"resource_changes"`
		Configuration struct {
			RootModule planModule `json:"root_module"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("failed to read the plan JSON: %w", err)
	}
	keys := map[string][]string{}
	configKeys(doc.Configuration.RootModule, "", keys)
	changes := make([]PlannedChange, 0, len(doc.ResourceChanges))
	for _, rc := range doc.ResourceChanges {
		mode := "managed"
		if rc.Mode == "data" {
			mode = "data"
		}
		module := moduleKeyRe.ReplaceAllString(rc.ModuleAddress, "")
		changes = append(changes, PlannedChange{Address: rc.Address, Mode: rc.Mode, Actions: rc.Change.Actions,
			Before: rc.Change.Before, After: rc.Change.After, AfterUnknown: rc.Change.AfterUnknown,
			ConfigKeys: keys[module+"|"+mode+"."+rc.Type+"."+rc.Name]})
	}
	return changes, nil
}

// binaryFor is what runs: the engine, or Terragrunt driving it.
func (e *Executor) binaryFor(s Session) string {
	if e.config.Terragrunt {
		return s.Binary("terragrunt")
	}
	return s.Binary(e.engineName())
}

// runEnv is the operation's environment, plus Terragrunt's settings.
func (e *Executor) runEnv(s Session) []string {
	env := append([]string{}, e.config.Env...)
	if e.config.Terragrunt {
		engine := s.Binary(e.engineName())
		env = append(env,
			"TG_TF_PATH="+engine, "TERRAGRUNT_TFPATH="+engine,
			"TG_NON_INTERACTIVE=true", "TERRAGRUNT_NON_INTERACTIVE=true",
			// Create the remote state backend (e.g. the S3 bucket) the
			// first time a unit uses it.
			"TG_BACKEND_BOOTSTRAP=true",
			"TG_NO_COLOR=true",
		)
	}
	return env
}
