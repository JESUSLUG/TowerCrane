package api

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

// appSelection is what a person chose to refresh in a project.
type appSelection struct {
	Apps   []string // instance names
	Groups []string // every Application of these groups; "" is the ones without group
	// Can says which ones of the groups the person may refresh (nil: all).
	Can func(instance string) bool
}

// RefreshApps is Refresh for some Applications: it reads the manifests and
// their code now and, when something they have to plan was merged, plans them
// again in the latest rollout, followed by the ones that depend on them, as
// after any merge. Changes of the other Applications are left for the next
// poll or the project's Refresh, so the new commits are not marked as handled
// here. What needs a whole new rollout is left to them too, and the message
// says so.
func (h *WebhookHandler) RefreshApps(ctx context.Context, project *models.Repository, sel appSelection) (*RefreshResult, error) {
	defer h.decide(project)()

	head, updated, err := h.readHead(ctx, project)
	if err != nil {
		return nil, err
	}
	files, layout := h.snapshots.Get(project.ID).Files, h.projects.Layout(project.ID)
	var names []string
	var missing error // one that is not in the manifests, or is not valid there
	heads := []string{fmt.Sprintf("%s (%s)", project.FullName, short(head))}
	code := map[string]*models.Repository{} // of each Application
	read := map[string]bool{project.ID: true}
	add := func(app *manifest.Application) error {
		name := app.Metadata.Name
		if code[name] != nil {
			return nil
		}
		repo, err := h.ops.codeRepo(project, app)
		if err != nil {
			return err
		}
		if !read[repo.ID] {
			sha, isNew, err := h.readHead(ctx, repo)
			if err != nil {
				return err
			}
			read[repo.ID], updated = true, updated || isNew
			heads = append(heads, fmt.Sprintf("%s (%s)", repo.FullName, short(sha)))
		}
		names, code[name] = append(names, name), repo
		return nil
	}
	for _, name := range sel.Apps {
		app, err := resolveApp(files, name, layout)
		if err != nil {
			missing = err
			continue
		}
		if err := add(app); err != nil {
			return nil, err
		}
	}
	if len(sel.Groups) > 0 {
		for _, app := range manifest.LoadIn(files, layout).Apps {
			if !slices.Contains(sel.Groups, app.Group) || (sel.Can != nil && !sel.Can(app.Metadata.Name)) {
				continue
			}
			if err := add(app); err != nil {
				return nil, err
			}
		}
	}
	if len(names) == 0 {
		if missing != nil {
			return nil, missing
		}
		return &RefreshResult{CommitSHA: head, Message: "No Applications to refresh: " + heads[0]}, nil
	}

	ev, err := h.evaluate(project, false)
	if err != nil {
		return nil, err
	}
	inputs, items := map[string]appInputs{}, map[string]*db.RolloutItem{}
	for _, in := range ev.inputs { // without the ones a Job runs
		inputs[in.App.Metadata.Name] = in
	}
	if ev.latest != nil {
		for _, it := range ev.latest.Items {
			items[it.Application] = it
		}
	}
	var pending, planning, waiting, whole, busy []string
	ready := map[string]bool{}
	for _, name := range names {
		in, ok := inputs[name]
		it := items[name]
		if !ok || !ev.newFor(in, it) {
			continue
		}
		pending = append(pending, name)
		ready[name] = it != nil && !ev.prunes[name].Destroy && !it.Prune && sameSet(it.DependsOn, in.App.Deps())
	}
	// One that waits for another can't be planned with it: the ones that
	// depend on it wait too.
	for more := true; more; {
		more = false
		for _, name := range pending {
			if ready[name] && ev.waitsForOthers(name, ready) {
				ready[name], more = false, true
			}
		}
	}
	for _, name := range pending {
		switch {
		case ready[name]:
			planning = append(planning, name)
		case ev.waitsForOthers(name, ready):
			waiting = append(waiting, name)
		default:
			whole = append(whole, name)
		}
	}
	if len(planning) > 0 {
		if planning, busy, err = h.rollouts.Replan(ev, project, code, planning); err != nil {
			return nil, err
		}
	}

	var says []string
	say := func(names []string, one, many string) {
		switch {
		case len(names) == 1:
			says = append(says, fmt.Sprintf(one, names[0]))
		case len(names) > 1:
			says = append(says, fmt.Sprintf(many, someNames(names)))
		}
	}
	say(planning, "New changes in %s: planning it", "New changes in %s: planning them")
	say(busy, "%s is being deployed right now. Refresh again when it ends", "%s are being deployed right now. Refresh again when they end")
	say(waiting, "%s has changes, but it depends on others that have to be deployed first. Refresh the project to deploy them in order",
		"%s have changes, but they depend on others that have to be deployed first. Refresh the project to deploy them in order")
	say(whole, "%s has changes that need a new rollout, such as being new or a change in dependsOn. Refresh the project to start it",
		"%s have changes that need a new rollout, such as being new or a change in dependsOn. Refresh the project to start it")
	if len(says) == 0 {
		if updated {
			says = append(says, fmt.Sprintf("Updated, nothing to deploy in %s: %s", someNames(names), strings.Join(heads, ", ")))
		} else {
			says = append(says, "Already up to date: "+strings.Join(heads, ", "))
		}
	}
	if missing != nil {
		says = append(says, missing.Error())
	}
	for _, name := range planning {
		log.Printf("rollout: %s %s: planning only what was asked: %s (%s)", project.FullName, short(head), name, ev.reasons[name])
	}
	return &RefreshResult{CommitSHA: head, Processing: len(planning) > 0, NeedsProject: len(waiting)+len(whole) > 0, Message: strings.Join(says, ". ")}, nil
}

// RefreshManifests reads the project's manifests now, so its pages show
// them. It plans nothing: what they change is left for the next poll.
func (h *WebhookHandler) RefreshManifests(ctx context.Context, project *models.Repository) (*RefreshResult, error) {
	defer h.decide(project)()
	head, updated, err := h.readHead(ctx, project)
	if err != nil {
		return nil, err
	}
	message := fmt.Sprintf("Manifests already up to date: %s (%s)", project.FullName, short(head))
	if updated {
		message = fmt.Sprintf("Manifests updated: %s (%s). What they change is planned in the next automatic check", project.FullName, short(head))
	}
	return &RefreshResult{CommitSHA: head, Message: message}, nil
}

// readHead reads the files of a repository at its current commit, and says
// whether they were not read before.
func (h *WebhookHandler) readHead(ctx context.Context, repo *models.Repository) (string, bool, error) {
	last := h.snapshots.Get(repo.ID)
	snap, err := h.snapshots.readSnapshot(ctx, h.gh, repo, "")
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", repo.FullName, err)
	}
	return snap.SHA, last == nil || last.SHA != snap.SHA, nil
}

// someNames lists a few names, or says how many there are.
func someNames(names []string) string {
	if len(names) > 4 {
		return fmt.Sprintf("%d Applications", len(names))
	}
	return strings.Join(names, ", ")
}

// waitsForOthers reports whether something an Application depends on,
// directly or not, has to be planned first and isn't being planned with it.
func (e *evaluation) waitsForOthers(name string, with map[string]bool) bool {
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
			if p, gone := e.prunes[d]; e.reasons[d] != "" && !with[d] && !(gone && p.Status != "") {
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

// Replan puts Applications and everything that depends on them back in the
// queue of the latest rollout, to be planned at the current commits. code is
// the repository with the code of each one. It returns the ones it put there,
// and the ones it left as they were because they, or one they go before or
// after, are running now.
func (e *RolloutEngine) Replan(ev *evaluation, project *models.Repository, code map[string]*models.Repository, names []string) (planned, busy []string, err error) {
	unlock := e.lock(ev.latest.ID)
	defer unlock()
	r, err := e.store.Get(ev.latest.ID) // it may have moved on meanwhile
	if err != nil {
		return nil, nil, err
	}
	if r.Status == "superseded" {
		return nil, names, nil
	}
	// Each one, with everything that depends on it.
	with := map[string]map[string]bool{}
	left := map[string]bool{}
	for _, name := range names {
		again := map[string]bool{name: true}
		for more := true; more; {
			more = false
			for _, it := range r.Items {
				if !again[it.Application] && !it.Prune && slices.ContainsFunc(it.DependsOn, func(d string) bool { return again[d] }) {
					again[it.Application], more = true, true
				}
			}
		}
		with[name] = again
		if slices.ContainsFunc(r.Items, func(it *db.RolloutItem) bool {
			return again[it.Application] && (it.Status == db.ItemPlanning || it.Status == db.ItemApplying)
		}) {
			for app := range again {
				left[app] = true
			}
		}
	}
	again := map[string]bool{}
	for _, name := range names {
		if left[name] {
			busy = append(busy, name)
			continue
		}
		planned = append(planned, name)
		for app := range with[name] {
			again[app] = true
		}
	}
	if len(planned) == 0 {
		return nil, busy, nil
	}

	var items []*db.RolloutItem
	var commits []db.RolloutCommit // the new ones, to comment about
	comment := func(name string, repo *models.Repository, sha, since string) {
		c := db.RolloutCommit{RepositoryID: repo.ID, SHA: sha, Since: since}
		c.Applications = slices.DeleteFunc(ev.affectedBy(c, repo.FullName), func(a string) bool { return !with[name][a] })
		if len(c.Applications) == 0 {
			return
		}
		same := slices.IndexFunc(commits, func(o db.RolloutCommit) bool { return o.RepositoryID == c.RepositoryID && o.SHA == c.SHA })
		if same < 0 {
			commits = append(commits, c)
			return
		}
		for _, a := range c.Applications {
			if !slices.Contains(commits[same].Applications, a) {
				commits[same].Applications = append(commits[same].Applications, a)
			}
		}
	}
	for _, it := range r.Items {
		if !again[it.Application] {
			continue
		}
		head, declared := ev.codeHeads[it.Application]
		if !declared {
			continue // no longer in the manifests
		}
		if slices.Contains(planned, it.Application) && e.comment != nil {
			since := it.ConfigSHA
			if since == "" {
				since = r.CommitSHA
			}
			if since != ev.configHead {
				comment(it.Application, project, ev.configHead, since)
			}
			if repo := code[it.Application]; repo.ID != project.ID && it.SourceSHA != head.SHA {
				comment(it.Application, repo, head.SHA, it.SourceSHA)
			}
		}
		it.ConfigSHA, it.SourceSHA, it.SourceRepo = ev.configHead, head.SHA, head.Repo
		items = append(items, it)
	}
	if err := e.store.Replan(r, items, withOlderCommits(commits, r.Commits)); err != nil {
		return nil, nil, err
	}
	go e.Advance(r.ID)
	return planned, busy, nil
}
