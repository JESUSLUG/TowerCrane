package api

import (
	"context"
	"fmt"
	"log"
	"slices"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

// RefreshApp is Refresh for one Application: it reads its manifests and its
// code now and, when something it has to plan was merged, plans it again in
// the latest rollout, followed by the ones that depend on it, as after any
// merge. Changes of the other Applications are left for the next poll or the
// project's Refresh, so the new commits are not marked as handled here. What
// needs a whole new rollout is left to them too, and the message says so.
func (h *WebhookHandler) RefreshApp(ctx context.Context, project *models.Repository, name string) (*RefreshResult, error) {
	defer h.decide(project)()

	known := map[string]string{} // what was already read
	read := func(repo *models.Repository) (string, error) {
		if last := h.snapshots.Get(repo.ID); last != nil {
			known[repo.FullName] = last.SHA
		}
		snap, err := h.snapshots.readSnapshot(ctx, h.gh, repo, "")
		if err != nil {
			return "", fmt.Errorf("%s: %w", repo.FullName, err)
		}
		return snap.SHA, nil
	}
	head, err := read(project)
	if err != nil {
		return nil, err
	}
	layout := h.projects.Layout(project.ID)
	app, err := resolveApp(h.snapshots.Get(project.ID).Files, name, layout)
	if err != nil {
		return nil, err
	}
	updated := known[project.FullName] != head
	heads := fmt.Sprintf("%s (%s)", project.FullName, short(head))
	code, err := h.ops.codeRepo(project, app)
	if err != nil {
		return nil, err
	}
	if code.ID != project.ID {
		sha, err := read(code)
		if err != nil {
			return nil, err
		}
		updated = updated || known[code.FullName] != sha
		heads += fmt.Sprintf(", %s (%s)", code.FullName, short(sha))
	}

	ev, err := h.evaluate(project, false)
	if err != nil {
		return nil, err
	}
	answer := func(format string, args ...any) (*RefreshResult, error) {
		return &RefreshResult{CommitSHA: head, Message: fmt.Sprintf(format, args...)}, nil
	}
	i := slices.IndexFunc(ev.inputs, func(in appInputs) bool { return in.App.Metadata.Name == name })
	var it *db.RolloutItem
	if ev.latest != nil {
		for _, x := range ev.latest.Items {
			if x.Application == name {
				it = x
			}
		}
	}
	switch {
	case i < 0 || !ev.newFor(ev.inputs[i], it): // i < 0: its Job runs it
		if updated {
			return answer("Updated, nothing to deploy in %s: %s", name, heads)
		}
		return answer("Already up to date: %s", heads)
	case ev.waitsForOthers(name):
		return answer("%s has changes, but it depends on others that have to be deployed first. Refresh the project to deploy them in order.", name)
	case it == nil || ev.prunes[name].Destroy || it.Prune || !sameSet(it.DependsOn, ev.inputs[i].App.Deps()):
		return answer("%s has changes that need a new rollout, such as being new or a change in dependsOn. Refresh the project to start it.", name)
	}
	ok, err := h.rollouts.Replan(ev, project, code, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return answer("%s is being deployed right now. Refresh again when it ends.", name)
	}
	log.Printf("rollout: %s %s: planning only %s (%s)", project.FullName, short(head), name, ev.reasons[name])
	return &RefreshResult{CommitSHA: head, Processing: true, Message: "New changes in " + name + ": planning it"}, nil
}

// waitsForOthers reports whether something an Application depends on,
// directly or not, has to be planned first.
func (e *evaluation) waitsForOthers(name string) bool {
	apps := map[string]*manifest.Application{}
	for _, a := range e.apps {
		apps[a.Metadata.Name] = a
	}
	seen := map[string]bool{name: true}
	for queue := []string{name}; len(queue) > 0; queue = queue[1:] {
		a := apps[queue[0]]
		if a == nil {
			continue
		}
		for _, d := range a.Deps() {
			if p, gone := e.prunes[d]; e.reasons[d] != "" && !(gone && p.Status != "") {
				return true
			}
			if !seen[d] {
				seen[d] = true
				queue = append(queue, d)
			}
		}
	}
	return false
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// Replan puts an Application and everything that depends on it back in the
// queue of the latest rollout, to be planned at the current commits. false:
// one of them is running now.
func (e *RolloutEngine) Replan(ev *evaluation, project, code *models.Repository, name string) (bool, error) {
	unlock := e.lock(ev.latest.ID)
	defer unlock()
	r, err := e.store.Get(ev.latest.ID) // it may have moved on meanwhile
	if err != nil {
		return false, err
	}
	if r.Status == "superseded" {
		return false, nil
	}
	again := map[string]bool{name: true}
	for more := true; more; {
		more = false
		for _, it := range r.Items {
			if !again[it.Application] && !it.Prune && slices.ContainsFunc(it.DependsOn, func(d string) bool { return again[d] }) {
				again[it.Application], more = true, true
			}
		}
	}
	var items []*db.RolloutItem
	var commits []db.RolloutCommit // the new ones, to comment about
	comment := func(repo *models.Repository, sha, since string) {
		c := db.RolloutCommit{RepositoryID: repo.ID, SHA: sha, Since: since}
		c.Applications = slices.DeleteFunc(ev.affectedBy(c, repo.FullName), func(a string) bool { return !again[a] })
		if len(c.Applications) > 0 {
			commits = append(commits, c)
		}
	}
	for _, it := range r.Items {
		if !again[it.Application] {
			continue
		}
		if it.Status == db.ItemPlanning || it.Status == db.ItemApplying {
			return false, nil
		}
		head, declared := ev.codeHeads[it.Application]
		if !declared {
			continue // no longer in the manifests
		}
		if it.Application == name && e.comment != nil {
			since := it.ConfigSHA
			if since == "" {
				since = r.CommitSHA
			}
			if since != ev.configHead {
				comment(project, ev.configHead, since)
			}
			if code.ID != project.ID && it.SourceSHA != head.SHA {
				comment(code, head.SHA, it.SourceSHA)
			}
		}
		it.ConfigSHA, it.SourceSHA, it.SourceRepo = ev.configHead, head.SHA, head.Repo
		items = append(items, it)
	}
	if err := e.store.Replan(r, items, withOlderCommits(commits, r.Commits)); err != nil {
		return false, err
	}
	go e.Advance(r.ID)
	return true, nil
}
