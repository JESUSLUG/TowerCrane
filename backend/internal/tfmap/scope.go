package tfmap

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

// ViolationKind classifies why a change is outside an Application's
// edit scope.
type ViolationKind string

const (
	// The changed file matches no editScope rule.
	ViolationFileNotInScope ViolationKind = "file-not-in-scope"
	// A changed block isn't allowed by the rules matching its file.
	ViolationBlockNotInScope ViolationKind = "block-not-in-scope"
	// A non-HCL file (or one TowerCrane can't parse) changed and no rule
	// allows the whole file (blocks: ["*"]).
	ViolationWholeFile ViolationKind = "whole-file-not-in-scope"
	// The plan changes a resource the edit scope doesn't cover.
	ViolationPlanOutOfScope ViolationKind = "plan-out-of-scope"
	// The change is in an allowed block or resource, but touches attributes
	// its rules don't allow (attributes/exclude).
	ViolationAttributeNotInScope ViolationKind = "attribute-not-in-scope"
)

type Violation struct {
	Kind    ViolationKind `json:"kind"`
	File    string        `json:"file,omitempty"`
	Block   string        `json:"block,omitempty"`
	Address string        `json:"address,omitempty"`
	Action  string        `json:"action,omitempty"`
	Message string        `json:"message"`
	// Blocks: for a file no rule covers, the blocks it changed (what a new
	// rule would have to allow).
	Blocks []string `json:"blocks,omitempty"`
	// Attributes: for an attribute violation, the attributes refused.
	Attributes []string `json:"attributes,omitempty"`
}

func (v Violation) String() string {
	target := v.File
	if v.Block != "" {
		target += " " + v.Block
	}
	if v.Address != "" {
		target = v.Address
		if v.Action != "" {
			target += " (" + v.Action + ")"
		}
	}
	return fmt.Sprintf("%s: %s", target, v.Message)
}

// underAny reports whether file lives in, or below, one of dirs.
func underAny(file string, dirs map[string]bool) bool {
	for d := path.Dir(file); ; d = path.Dir(d) {
		if dirs[d] {
			return true
		}
		if d == "." || d == "/" {
			return false
		}
	}
}

// isIgnoredFile lists files that can never affect what tofu does.
func isIgnoredFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	return strings.HasSuffix(base, ".md") || base == "license" || base == ".gitignore" || manifest.IsManifestPath(p)
}

// AppFiles returns which of changed belong to an Application: files inside
// its module tree in either version (the new tree is what gets applied, the
// old tree is what a removed module call would destroy).
func AppFiles(app *manifest.Application, oldFiles, newFiles map[string]string, changed []string) []string {
	dirs := ReachableDirs(newFiles, app.Spec.Source.Path)
	for d := range ReachableDirs(oldFiles, app.Spec.Source.Path) {
		dirs[d] = true
	}
	extra := ExtraFiles(newFiles, app.Spec.Source.Path)
	for f := range ExtraFiles(oldFiles, app.Spec.Source.Path) {
		extra[f] = true
	}
	var out []string
	for _, p := range changed {
		if (underAny(p, dirs) || extra[p]) && !isIgnoredFile(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// DiffGate checks the files and blocks a commit changed against the
// Application's edit scope. oldFiles/newFiles hold the .tf content of both
// versions; changed lists every changed path in the repository.
func DiffGate(app *manifest.Application, oldFiles, newFiles map[string]string, changed []string) []Violation {
	scope := app.Spec.EditScope
	var out []Violation
	for _, p := range AppFiles(app, oldFiles, newFiles, changed) {
		if scope.All {
			continue
		}
		var rules []manifest.EditRule
		for _, r := range scope.Rules {
			for _, g := range r.Files {
				if manifest.MatchGlob(g, p) {
					rules = append(rules, r)
					break
				}
			}
		}
		if len(rules) == 0 {
			v := Violation{Kind: ViolationFileNotInScope, File: p, Message: "no editScope rule covers this file"}
			if strings.HasSuffix(p, ".tf") || strings.HasSuffix(p, ".hcl") {
				if blocks, err := ChangedBlocks(p, oldFiles[p], newFiles[p]); err == nil && len(blocks) > 0 {
					v.Blocks = blocks
					v.Message += " (it changes " + strings.Join(blocks, ", ") + ")"
				}
			}
			out = append(out, v)
			continue
		}
		wholeFile := false
		for _, r := range rules {
			for _, b := range r.Blocks {
				if b == "*" {
					wholeFile = true
				}
			}
		}

		var blocks []string
		var err error
		hcl := strings.HasSuffix(p, ".tf") || strings.HasSuffix(p, ".hcl")
		if hcl {
			blocks, err = ChangedBlocks(p, oldFiles[p], newFiles[p])
		}
		if !hcl || err != nil {
			if !wholeFile {
				msg := "not a Terraform file: only a rule with blocks [\"*\"] can allow changing it"
				if err != nil {
					msg = "TowerCrane can't parse this file (" + err.Error() + "): only a rule with blocks [\"*\"] can allow it"
				}
				out = append(out, Violation{Kind: ViolationWholeFile, File: p, Message: msg})
			}
			continue
		}

		for _, id := range blocks {
			var matching []manifest.EditRule
			for _, r := range rules {
				if matchesAny(r.Blocks, id, manifest.MatchBlock) {
					matching = append(matching, r)
				}
			}
			if len(matching) == 0 {
				out = append(out, Violation{Kind: ViolationBlockNotInScope, File: p, Block: id,
					Message: "changed, but the editScope rules for this file only allow " + strings.Join(allowedPatterns(rules), ", ")})
				continue
			}
			if v, bad := diffAttributes(p, id, oldFiles[p], newFiles[p], matching); bad {
				out = append(out, v)
			}
		}
	}
	return out
}

// diffAttributes checks the attributes changed inside an allowed block
// against the matching rules' attribute limits (see attributes.go).
func diffAttributes(file, id, oldContent, newContent string, matching []manifest.EditRule) (Violation, bool) {
	for _, r := range matching {
		if !limitsAttributes(r) {
			return Violation{}, false
		}
	}
	changed, removed, ok := blockAttributeChanges(file, oldContent, newContent, id)
	if !ok {
		return Violation{}, false // nothing to compare in the file: the plan check decides
	}
	var refused []string
	for _, root := range changed {
		allowed := false
		for _, r := range matching {
			if rootAllowed(r, root, removed[root]) {
				allowed = true
				break
			}
		}
		if !allowed {
			refused = append(refused, root)
		}
	}
	if len(refused) == 0 {
		return Violation{}, false
	}
	limits := make([]string, len(matching))
	for i, r := range matching {
		limits[i] = describeAttrRule(r)
	}
	return Violation{Kind: ViolationAttributeNotInScope, File: file, Block: id, Attributes: refused,
		Message: fmt.Sprintf("changes %s, but the editScope only allows %s in it", strings.Join(refused, ", "), strings.Join(limits, "; "))}, true
}

// AllowedAddresses is the set of plan addresses an Application may change.
type AllowedAddresses struct {
	all   bool
	exact map[string]bool
	trees []string // allowed address prefixes (module instances)
}

// Matches reports whether a plan address is covered.
func (a AllowedAddresses) Matches(address string) bool {
	if a.all {
		return true
	}
	norm := NormalizeAddress(address)
	if a.exact[norm] {
		return true
	}
	for _, t := range a.trees {
		if strings.HasPrefix(norm, t) {
			return true
		}
	}
	return false
}

// Describe lists the allowed addresses (for messages and the UI).
func (a AllowedAddresses) Describe() []string {
	if a.all {
		return []string{"*"}
	}
	var out []string
	for e := range a.exact {
		out = append(out, e)
	}
	for _, t := range a.trees {
		out = append(out, t+"*")
	}
	sort.Strings(out)
	return out
}

// NormalizeAddress strips instance keys from a plan address:
// module.a["x"].aws_instance.main[0] -> module.a.aws_instance.main.
func NormalizeAddress(address string) string { return manifest.StripIndexes(address) }

// Allowed computes the plan addresses an Application's rules allow, given
// the repository's .tf files at the commit being applied:
//
//   - an allowed resource/data block allows that resource in every instance
//     of its module;
//   - an allowed module call allows everything inside that module instance;
//   - with dependents: true, whatever uses an allowed block (directly or
//     through locals, variables, outputs and module calls) is allowed too.
func Allowed(app *manifest.Application, files map[string]string) AllowedAddresses {
	if app.Spec.EditScope.All {
		return AllowedAddresses{all: true}
	}
	return allowedFrom(buildModel(files, app.Spec.Source.Path), app.Spec.EditScope.Rules)
}

// allowedFrom is Allowed for some rules of the Application.
func allowedFrom(m *moduleModel, rules []manifest.EditRule) AllowedAddresses {
	allowed := map[symKey]bool{}
	var queue []symKey
	for _, r := range rules {
		for key, info := range m.symbols {
			if !matchesAny(r.Files, info.file, manifest.MatchGlob) || !matchesAny(r.Blocks, key.id, manifest.MatchBlock) {
				continue
			}
			allowed[key] = true
			if r.Dependents {
				queue = append(queue, key)
			}
		}
	}

	// Reverse references: who uses each symbol (same directory).
	users := map[symKey][]symKey{}
	for key, info := range m.symbols {
		for _, ref := range info.refs {
			target := symKey{key.dir, ref}
			users[target] = append(users[target], key)
		}
	}
	visited := map[symKey]bool{}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if visited[k] {
			continue
		}
		visited[k] = true

		next := append([]symKey{}, users[k]...)
		// A Terragrunt input arrives in the unit's module as a variable.
		if m.unitDir != "" && k.dir == m.unitDir && strings.HasPrefix(k.id, "inputs.") && m.moduleRoot != "" {
			next = append(next, symKey{m.moduleRoot, "variable." + strings.TrimPrefix(k.id, "inputs.")})
		}
		// A module's output flows to whatever uses the module call.
		if strings.HasPrefix(k.id, "output.") {
			for dir, calls := range m.calls {
				for name, target := range calls {
					if target == k.dir {
						next = append(next, users[symKey{dir, "module." + name}]...)
					}
				}
			}
		}
		for _, u := range next {
			allowed[u] = true
			queue = append(queue, u)
		}
	}

	res := AllowedAddresses{exact: map[string]bool{}}
	for key := range allowed {
		// With dependents, a Terragrunt unit's inputs.<key> is followed into
		// its module (above), and dependency/local blocks flow through the
		// inputs that use them. Anything else of the unit (inputs that
		// aren't an object literal, terraform, include, generate...) or a
		// remote module can't be followed: it may change the whole module.
		if m.unitDir != "" && key.dir == m.unitDir && visited[key] && !traceableUnitSymbol(key.id, m) {
			return AllowedAddresses{all: true}
		}
		for _, prefix := range m.prefixes[key.dir] {
			switch {
			case strings.HasPrefix(key.id, "resource."):
				res.exact[prefix+strings.TrimPrefix(key.id, "resource.")] = true
			case strings.HasPrefix(key.id, "data."):
				res.exact[prefix+key.id] = true
			case strings.HasPrefix(key.id, "module."):
				res.trees = append(res.trees, prefix+key.id+".")
			}
		}
	}
	sort.Strings(res.trees)
	return res
}

// traceableUnitSymbol: a unit symbol whose effect on the module is followed
// precisely (see Allowed).
func traceableUnitSymbol(id string, m *moduleModel) bool {
	switch {
	case strings.HasPrefix(id, "inputs."):
		return m.moduleRoot != ""
	case strings.HasPrefix(id, "dependency."), strings.HasPrefix(id, "local."):
		return true
	}
	return false
}

func matchesAny(patterns []string, s string, match func(string, string) bool) bool {
	for _, p := range patterns {
		if match(p, s) {
			return true
		}
	}
	return false
}

// PlanChange is one resource change from `tofu show -json` (resource_changes).
type PlanChange struct {
	Address string
	// Action is create, update, delete or replace ("" for no-op/read).
	Action string
	// Detailed: Before/After/AfterUnknown/ConfigKeys were read from the
	// plan (needed by rules that limit attributes).
	Detailed                    bool
	Before, After, AfterUnknown any
	ConfigKeys                  []string
}

// PlanActionFromTofu maps tofu's actions list to a single action.
func PlanActionFromTofu(actions []string) string {
	has := map[string]bool{}
	for _, a := range actions {
		has[a] = true
	}
	switch {
	case has["delete"] && has["create"]:
		return manifest.ActionReplace
	case has["create"]:
		return manifest.ActionCreate
	case has["update"]:
		return manifest.ActionUpdate
	case has["delete"]:
		return manifest.ActionDelete
	}
	return "" // no-op, read
}

// PlanGate checks the real plan against the Application's editScope:
// every changed resource must be covered. (How the plan is applied is
// decided separately by the syncPolicy rules, see manifest.Decide.)
func PlanGate(app *manifest.Application, files map[string]string, changes []PlanChange) []Violation {
	rules := app.Spec.EditScope.Rules
	attrLimited := false
	for _, r := range rules {
		attrLimited = attrLimited || limitsAttributes(r)
	}
	if app.Spec.EditScope.All || !attrLimited {
		return planGateByAddress(app, files, changes, Allowed(app, files))
	}

	// Some rule limits attributes: each change must be allowed by one rule
	// as a whole (its address, and its attributes if that rule limits them).
	m := buildModel(files, app.Spec.Source.Path)
	perRule := make([]AllowedAddresses, len(rules))
	for i := range rules {
		perRule[i] = allowedFrom(m, rules[i:i+1])
	}
	var out []Violation
	for _, c := range changes {
		if c.Action == "" {
			continue
		}
		ok, covered := false, false
		var refused, limits []string
		for i, r := range rules {
			if !perRule[i].Matches(c.Address) {
				continue
			}
			covered = true
			if !limitsAttributes(r) {
				ok = true
				break
			}
			allowed, bad := planChangeAllowedBy(r, c)
			if allowed {
				ok = true
				break
			}
			refused = append(refused, bad...)
			limits = append(limits, describeAttrRule(r))
		}
		switch {
		case ok:
		case !covered:
			out = append(out, planOutOfScope(app, files, c))
		default:
			v := Violation{Kind: ViolationAttributeNotInScope, Address: c.Address, Action: c.Action, Attributes: dedupe(sortedCopy(refused))}
			switch {
			case c.Action != manifest.ActionUpdate && c.Action != manifest.ActionReplace:
				v.Message = fmt.Sprintf("the plan would %s it, but the editScope only allows changing %s of it", c.Action, strings.Join(limits, "; "))
			case !c.Detailed:
				v.Message = "its rule limits attributes, but TowerCrane couldn't read the plan's attribute values"
			default:
				v.Message = fmt.Sprintf("the plan would %s it, changing %s, but the editScope only allows %s for it",
					c.Action, strings.Join(v.Attributes, ", "), strings.Join(limits, "; "))
			}
			if file, block, found := locateResource(app, files, c.Address); found {
				v.File, v.Block = file, block
			}
			out = append(out, v)
		}
	}
	return out
}

func sortedCopy(s []string) []string {
	out := append([]string{}, s...)
	sort.Strings(out)
	return out
}

func planOutOfScope(app *manifest.Application, files map[string]string, c PlanChange) Violation {
	v := Violation{Kind: ViolationPlanOutOfScope, Address: c.Address, Action: c.Action,
		Message: "the plan would " + c.Action + " it, but no allowed block reaches it"}
	if file, block, ok := locateResource(app, files, c.Address); ok {
		v.File, v.Block = file, block
		v.Message += " (it is " + block + " in " + file + ")"
	}
	return v
}

// planGateByAddress is PlanGate when no rule limits attributes.
func planGateByAddress(app *manifest.Application, files map[string]string, changes []PlanChange, allowed AllowedAddresses) []Violation {
	var out []Violation
	for _, c := range changes {
		if c.Action == "" {
			continue
		}
		if !allowed.Matches(c.Address) {
			out = append(out, planOutOfScope(app, files, c))
		}
	}
	return out
}

// allowedPatterns lists the block patterns of some rules, without repeats.
func allowedPatterns(rules []manifest.EditRule) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rules {
		for _, b := range r.Blocks {
			if !seen[b] {
				seen[b] = true
				out = append(out, b)
			}
		}
	}
	return out
}

// locateResource finds the block (resource.<type>.<name> or data...) and the
// file of a plan address in the Application's module tree.
func locateResource(app *manifest.Application, files map[string]string, address string) (file, block string, ok bool) {
	norm := NormalizeAddress(address)
	m := buildModel(files, app.Spec.Source.Path)
	for dir, prefixes := range m.prefixes {
		for _, prefix := range prefixes {
			if !strings.HasPrefix(norm, prefix) {
				continue
			}
			rest := strings.TrimPrefix(norm, prefix)
			id := "resource." + rest
			if strings.HasPrefix(rest, "data.") {
				id = rest
			}
			if info, found := m.symbols[symKey{dir, id}]; found {
				return info.file, id, true
			}
		}
	}
	return "", "", false
}

// Suggest explains how the editScope could allow what the violations
// block: the rules to merge in the Application's manifest. Empty when it
// can't say (nothing addressable).
func Suggest(app *manifest.Application, vs []Violation) string {
	byFile := map[string][]string{}
	var order []string
	add := func(file, block string) {
		if file == "" || block == "" {
			return
		}
		if _, ok := byFile[file]; !ok {
			order = append(order, file)
		}
		for _, b := range byFile[file] {
			if b == block {
				return
			}
		}
		byFile[file] = append(byFile[file], block)
	}
	planned := false
	var attrs []Violation
	for _, v := range vs {
		switch v.Kind {
		case ViolationAttributeNotInScope:
			attrs = append(attrs, v)
		case ViolationFileNotInScope:
			if len(v.Blocks) == 0 {
				add(v.File, "*")
			}
			for _, b := range v.Blocks {
				add(v.File, b)
			}
		case ViolationBlockNotInScope:
			add(v.File, v.Block)
		case ViolationWholeFile:
			add(v.File, "*")
		case ViolationPlanOutOfScope:
			planned = true
			add(v.File, v.Block)
		}
	}
	if len(order) == 0 && len(attrs) == 0 {
		return ""
	}
	var b strings.Builder
	if len(order) == 0 {
		writeAttrSuggestions(&b, app, attrs)
		return strings.TrimRight(b.String(), "\n")
	}
	if !app.Spec.EditScope.All && len(app.Spec.EditScope.Rules) == 0 {
		b.WriteString("This Application has no editScope, so nothing may change (deny by default); a sandbox can use editScope: {all: true}.\n")
	}
	fmt.Fprintf(&b, "To allow it, merge in %s (add the blocks to an existing rule for the same file, if there is one):\n", app.File)
	b.WriteString("  editScope:\n    rules:\n")
	for _, f := range order {
		quoted := make([]string, len(byFile[f]))
		for i, blk := range byFile[f] {
			quoted[i] = fmt.Sprintf("%q", blk)
		}
		fmt.Fprintf(&b, "      - files: [%q]\n        blocks: [%s]\n", f, strings.Join(quoted, ", "))
	}
	if planned {
		b.WriteString("If these plan changes come from a block you already allow (a variable, an input, a local), add dependents: true to that rule instead.\n")
	}
	writeAttrSuggestions(&b, app, attrs)
	return strings.TrimRight(b.String(), "\n")
}

// writeAttrSuggestions explains how to allow refused attributes.
func writeAttrSuggestions(b *strings.Builder, app *manifest.Application, vs []Violation) {
	for _, v := range vs {
		where := v.Address
		if where == "" {
			where = v.File + " " + v.Block
		}
		if len(v.Attributes) == 0 {
			fmt.Fprintf(b, "%s: its rule only allows changing some attributes; creating or deleting it needs a rule for the whole block in %s.\n", where, app.File)
			continue
		}
		quoted := make([]string, len(v.Attributes))
		for i, a := range v.Attributes {
			quoted[i] = fmt.Sprintf("%q", a)
		}
		fmt.Fprintf(b, "To allow %s on %s, add them to the attributes of its rule in %s (or remove them from exclude):\n        attributes: [..., %s]\n",
			strings.Join(v.Attributes, ", "), where, app.File, strings.Join(quoted, ", "))
	}
}

// NodeEditable reports whether an Application's rules allow changing a
// map node's block.
func NodeEditable(app *manifest.Application, n Node) bool {
	if app.Spec.EditScope.All {
		return true
	}
	for _, r := range app.Spec.EditScope.Rules {
		if matchesAny(r.Files, n.FilePath, manifest.MatchGlob) && matchesAny(r.Blocks, n.BlockAddress(), manifest.MatchBlock) {
			return true
		}
	}
	return false
}
