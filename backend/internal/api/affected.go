package api

import (
	"fmt"
	"slices"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/tfmap"
)

// A rollout only plans the Applications a commit can affect. Each one is
// compared with where it last ended well (applied, no changes or
// unchanged): the manifests' commit and its code's commit (the same
// repository, or its spec.source.repo). It is planned when its manifest or
// Group changed something a plan depends on, or the engine it takes from the
// Project manifest did (see manifest.Changes: syncPolicy, editScope or
// spec.access, for example, change no plan), when any of
// its code changed (directories, modules, Terragrunt includes such as
// root.hcl), when it never ended well, or when an Application it depends on
// is planned (its inputs may change). The rest is "unchanged".
//
// Without anything to plan there is no rollout. Nor when everything that
// would be planned was already tried by the latest rollout and nothing about
// it changed since (see somethingNew): it waits for a retry or a "yes", which
// a commit about something else must not take away.

// changesFunc returns the files changed in a repository between two
// commits, or an error (then the Application is planned, to be safe).
type changesFunc func(repo, base, head string) ([]string, error)

// manifestFunc returns a manifest at an older commit of the configuration
// repository, or an error (then the Application is planned, to be safe).
type manifestFunc func(file, sha string) (string, error)

// planReason says why an Application is planned; "" means unchanged.
type planReason = string

// appInputs is what the rollout knows about one Application.
type appInputs struct {
	App      *manifest.Application
	Files    map[string]string // its code's files plus the manifests
	Settled  db.Settled        // where it last ended well (zero: never)
	CodeRepo string            // full name of its code repository
	CodeHead string            // its code's current commit
	CodeErr  error             // its code could not be read
	// CodeBack: the running rollout was destroying it because its code was
	// gone, and the code is there again.
	CodeBack bool
}

// affectedApps decides, for every Application, whether the rollout plans it.
func affectedApps(inputs []appInputs, configRepo, configHead string, changes changesFunc, before manifestFunc) map[string]planReason {
	reasons := map[string]planReason{}
	for _, in := range inputs {
		name := in.App.Metadata.Name
		if in.Settled.ConfigSHA == "" {
			reasons[name] = "never applied by a rollout"
			continue
		}
		if why, err := touchesSince(in, configRepo, configHead, changes, before, false); err != nil {
			reasons[name] = err.Error() + ": planning to be safe"
		} else if why != "" {
			reasons[name] = why
		} else if in.CodeBack {
			// Restored as it was last applied, nothing changed. But the
			// rollout can't go on with a destroy that no longer applies.
			reasons[name] = "its code is back while its destroy was pending"
		}
	}

	addDependents(inputs, reasons)
	return reasons
}

// addDependents gives a reason to everything that depends, directly or not,
// on an Application that has one: its inputs may change.
func addDependents(inputs []appInputs, reasons map[string]planReason) {
	for {
		added := false
		for _, in := range inputs {
			name := in.App.Metadata.Name
			if reasons[name] != "" {
				continue
			}
			for _, d := range in.App.Deps() {
				if reasons[d] != "" {
					reasons[name] = fmt.Sprintf("depends on %s, which is planned", d)
					added = true
					break
				}
			}
		}
		if !added {
			return
		}
	}
}

// touchesSince says what changed for one Application since in.Settled that its
// plan depends on; with policy, also what decides over that plan (such as
// syncPolicy).
func touchesSince(in appInputs, configRepo, configHead string, changes changesFunc, before manifestFunc, policy bool) (string, error) {
	compare := func(repo, base, head string) ([]string, error) {
		if base == head {
			return nil, nil
		}
		files, err := changes(repo, base, head)
		if err != nil {
			return nil, fmt.Errorf("could not compare %s with %s", repo, short(base))
		}
		return files, nil
	}
	if in.CodeErr != nil {
		return "", fmt.Errorf("could not read %s", in.CodeRepo)
	}
	configChanged, err := compare(configRepo, in.Settled.ConfigSHA, configHead)
	if err != nil {
		return "", err
	}
	manifests := map[string]string{in.App.File: "its manifest", in.App.GroupFile: "its group", in.App.ProjectFile: "the project's engine"}
	delete(manifests, "")
	for _, p := range configChanged {
		what, ok := manifests[p]
		if !ok {
			continue
		}
		old, err := before(p, in.Settled.ConfigSHA)
		if err != nil {
			return "", fmt.Errorf("could not read %s at %s", p, short(in.Settled.ConfigSHA))
		}
		if plan, decides := manifest.Changes(old, in.Files[p]); plan || (policy && decides) {
			return what + " changed", nil
		}
	}

	// Code in the configuration repository.
	codeChanged := slices.DeleteFunc(slices.Clone(configChanged), func(p string) bool { return manifests[p] != "" })
	if !sameRepo(in.CodeRepo, configRepo) {
		base := in.Settled.SourceSHA
		if base == "" {
			return "its code repository was never compared", nil
		}
		if codeChanged, err = compare(in.CodeRepo, base, in.CodeHead); err != nil {
			return "", err
		}
	}
	if own := tfmap.AppFiles(in.App, in.Files, in.Files, codeChanged); len(own) > 0 {
		where := own[0]
		if !sameRepo(in.CodeRepo, configRepo) {
			where = in.CodeRepo + ": " + where
		}
		if len(own) == 1 {
			return where + " changed", nil
		}
		return fmt.Sprintf("%s and %d more file(s) changed", where, len(own)-1), nil
	}
	return "", nil
}

// pendingDestroy reports whether a rollout (nil: none) is still running and
// hasn't ended the destroy of an Application whose code was gone.
func pendingDestroy(r *db.Rollout, name string) bool {
	return r != nil && r.Status == "running" && slices.ContainsFunc(r.Items, func(it *db.RolloutItem) bool {
		return it.Application == name && it.Prune && !db.ItemFinished(it.Status)
	})
}

// evaluation is what a project's current commits mean for its Applications.
type evaluation struct {
	configRepo, configHead string
	// projectFile is the Project manifest ("" without one).
	projectFile string
	apps        []*manifest.Application // without the ones of a Job
	inputs      []appInputs
	codeHeads   map[string]codeHead
	prunes      map[string]pruneItem
	latest      *db.Rollout // nil: none yet
	reasons     map[string]planReason
	changes     changesFunc
	before      manifestFunc
}

// unread returns why some Application's code could not be read, if any.
func (e *evaluation) unread() error {
	for _, in := range e.inputs {
		if in.CodeErr != nil {
			return fmt.Errorf("%s: %w", in.CodeRepo, in.CodeErr)
		}
	}
	return nil
}

// somethingNew reports whether a rollout would do anything the latest one
// didn't already try.
func (e *evaluation) somethingNew() bool {
	tried := map[string]*db.RolloutItem{}
	if e.latest != nil {
		declared := map[string]bool{}
		for _, in := range e.inputs {
			declared[in.App.Metadata.Name] = true
		}
		for _, it := range e.latest.Items {
			tried[it.Application] = it
			if e.latest.Status == "running" && !db.ItemFinished(it.Status) && !declared[it.Application] {
				return true // it must not go on with an Application that is gone
			}
		}
	}
	for _, in := range e.inputs {
		if e.newFor(in, tried[in.App.Metadata.Name]) {
			return true
		}
	}
	return false
}

// newFor reports whether an Application has to be planned for something that
// came after its item in the latest rollout (nil: it isn't there).
func (e *evaluation) newFor(in appInputs, it *db.RolloutItem) bool {
	prune, gone := e.prunes[in.App.Metadata.Name]
	if (gone && prune.Status != "") || (!gone && e.reasons[in.App.Metadata.Name] == "") {
		return false // nothing to plan
	}
	if it == nil || it.Prune != prune.Destroy {
		return true
	}
	in.Settled = db.Settled{ConfigSHA: e.latest.CommitSHA, SourceSHA: it.SourceSHA}
	if it.ConfigSHA != "" {
		in.Settled.ConfigSHA = it.ConfigSHA
	}
	if it.Prune {
		in.Settled.SourceSHA = in.CodeHead // its code is still gone
	}
	return e.changed(in, e.configHead)
}

// changed reports whether something about an Application is different since
// in.Settled: its plan, what decides over it, or what may unblock it.
func (e *evaluation) changed(in appInputs, configHead string) bool {
	if why, err := touchesSince(in, e.configRepo, configHead, e.changes, e.before, true); err != nil || why != "" {
		return true
	}
	if e.projectFile == "" || in.Settled.ConfigSHA == configHead {
		return false
	}
	// What may unblock it, such as a cloud account added to the project.
	files, err := e.changes(e.configRepo, in.Settled.ConfigSHA, configHead)
	if err != nil {
		return true
	}
	if !slices.Contains(files, e.projectFile) {
		return false
	}
	old, err := e.before(e.projectFile, in.Settled.ConfigSHA)
	if err != nil {
		return true
	}
	_, policy := manifest.Changes(old, in.Files[e.projectFile])
	return policy
}

// affectedBy lists the Applications a commit of a repository affects, directly
// or through dependsOn, compared with the one handled before it. What can't be
// compared counts as affected.
func (e *evaluation) affectedBy(c db.RolloutCommit, repo string) []string {
	reasons := map[string]planReason{}
	for _, in := range e.inputs {
		head := e.configHead
		switch {
		case c.Since == "":
			reasons[in.App.Metadata.Name] = "nothing to compare with"
			continue
		case sameRepo(repo, e.configRepo):
			// Code in another repository didn't change with this commit.
			head, in.CodeHead, in.CodeErr = c.SHA, c.SHA, nil
			in.Settled = db.Settled{ConfigSHA: c.Since, SourceSHA: c.SHA}
		case sameRepo(repo, in.CodeRepo):
			in.CodeHead = c.SHA
			in.Settled = db.Settled{ConfigSHA: head, SourceSHA: c.Since}
		default:
			continue
		}
		if e.changed(in, head) {
			reasons[in.App.Metadata.Name] = "changed"
		}
	}
	addDependents(e.inputs, reasons)
	names := []string{}
	for _, in := range e.inputs {
		if reasons[in.App.Metadata.Name] != "" {
			names = append(names, in.App.Metadata.Name)
		}
	}
	return names
}
