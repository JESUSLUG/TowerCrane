package tfmap

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
)

// Attribute scope: an editScope rule may limit WHICH ATTRIBUTES of the
// resources it allows may change (attributes, minus exclude). It is checked
// on the real plan, attribute by attribute (before vs after), because a value
// usually arrives through a variable or an input, not on the attribute's own
// line. The diff check only sees the attributes written literally in the
// block, and catches the ones removed from it (the plan only knows the new
// configuration).
//
// Paths are dot-separated without list indexes: "instance_type",
// "tags.Owner", "ingress.from_port". A pattern allows a path and everything
// below it ("tags" allows "tags.Owner"); "*" matches any run of characters.
//
// Only attributes the code sets count (the plan's configuration): what the
// provider computes (id, arn, public_ip...) follows from them.

// attrMatch reports whether an attribute pattern covers a path.
func attrMatch(pattern, p string) bool {
	if pattern == p || strings.HasPrefix(p, pattern+".") {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return false
	}
	re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "(\\..*)?$"
	ok, _ := regexp.MatchString(re, p)
	return ok
}

// limitsAttributes: the rule restricts which attributes may change.
func limitsAttributes(r manifest.EditRule) bool { return len(r.Attributes) > 0 || len(r.Exclude) > 0 }

// attrAllowed: a changed path passes the rule's attributes and exclude.
func attrAllowed(r manifest.EditRule, p string) bool {
	for _, x := range r.Exclude {
		if attrMatch(x, p) {
			return false
		}
	}
	if len(r.Attributes) == 0 {
		return true
	}
	for _, a := range r.Attributes {
		if attrMatch(a, p) {
			return true
		}
	}
	return false
}

// rootAllowed is attrAllowed for a top-level attribute or nested block whose
// HCL changed (the diff can't tell which part of it). A rule allowing only
// part of it ("tags.Owner") lets the plan decide; a removed one must be
// allowed whole, since the plan won't see it any more.
func rootAllowed(r manifest.EditRule, root string, removed bool) bool {
	for _, x := range r.Exclude {
		if attrMatch(x, root) {
			return false
		}
	}
	if len(r.Attributes) == 0 {
		return true
	}
	for _, a := range r.Attributes {
		if attrMatch(a, root) || (!removed && strings.HasPrefix(a, root+".")) {
			return true
		}
	}
	return false
}

var listIndexRe = regexp.MustCompile(`\[\d+\]`)

// changedPaths lists the leaf paths whose value differs between before and
// after, or is only known after apply.
func changedPaths(before, after, unknown any) []string {
	set := map[string]bool{}
	var walk func(p string, b, a, u any)
	walk = func(p string, b, a, u any) {
		if u == true {
			set[p] = true
			return
		}
		bm, bIsMap := b.(map[string]any)
		am, aIsMap := a.(map[string]any)
		um, _ := u.(map[string]any)
		if (bIsMap || b == nil) && (aIsMap || a == nil) && (bIsMap || aIsMap) {
			keys := map[string]bool{}
			for k := range bm {
				keys[k] = true
			}
			for k := range am {
				keys[k] = true
			}
			for k := range um {
				keys[k] = true
			}
			for k := range keys {
				child := k
				if p != "" {
					child = p + "." + k
				}
				walk(child, bm[k], am[k], um[k])
			}
			return
		}
		bl, bIsList := b.([]any)
		al, aIsList := a.([]any)
		ul, _ := u.([]any)
		if bIsList && aIsList && len(bl) == len(al) {
			for i := range al {
				var ui any
				if i < len(ul) {
					ui = ul[i]
				}
				walk(p, bl[i], al[i], ui) // list elements share the list's path
			}
			return
		}
		if !reflect.DeepEqual(b, a) {
			set[p] = true
		}
	}
	walk("", before, after, unknown)
	delete(set, "")
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, listIndexRe.ReplaceAllString(p, ""))
	}
	sort.Strings(out)
	return dedupe(out)
}

func dedupe(sorted []string) []string {
	out := sorted[:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// PlanAttributes are the attributes a planned update or replace changes,
// among the ones the code sets.
func PlanAttributes(c PlanChange) []string {
	configured := map[string]bool{}
	for _, k := range c.ConfigKeys {
		configured[k] = true
	}
	var out []string
	for _, p := range changedPaths(c.Before, c.After, c.AfterUnknown) {
		root := p
		if i := strings.Index(p, "."); i >= 0 {
			root = p[:i]
		}
		if configured[root] {
			out = append(out, p)
		}
	}
	return out
}

// planChangeAllowedBy says whether a rule with an attribute limit allows a
// planned change of a resource it covers, and which attributes it refuses.
// Creating or deleting the resource is more than changing some attributes.
func planChangeAllowedBy(r manifest.EditRule, c PlanChange) (bool, []string) {
	if c.Action != manifest.ActionUpdate && c.Action != manifest.ActionReplace {
		return false, nil
	}
	if !c.Detailed {
		return false, nil // no attribute values to check: fail closed
	}
	var refused []string
	for _, p := range PlanAttributes(c) {
		if !attrAllowed(r, p) {
			refused = append(refused, p)
		}
	}
	return len(refused) == 0, refused
}

// blockAttributeChanges returns the top-level attributes and nested blocks
// that changed inside one block of a file (removed: gone in the new version).
// ok is false when the block has no body to compare (e.g. inputs.<key>).
func blockAttributeChanges(filename, oldContent, newContent, id string) (changed []string, removed map[string]bool, ok bool) {
	body := func(content string) (*hclsyntax.Body, []byte) {
		if strings.TrimSpace(content) == "" {
			return nil, nil
		}
		syms, err := parseSymbols(filename, content)
		if err != nil {
			return nil, nil
		}
		for _, s := range syms {
			if s.id == id && s.body != nil {
				return s.body, []byte(content)
			}
		}
		return nil, nil
	}
	parts := func(b *hclsyntax.Body, src []byte) map[string]string {
		out := map[string]string{}
		if b == nil {
			return out
		}
		text := func(r hcl.Range) string { return string(r.SliceBytes(src)) }
		for name, attr := range b.Attributes {
			out[name] = text(attr.SrcRange)
		}
		for _, nb := range b.Blocks {
			out[nb.Type] += text(nb.Range()) + "\x00"
		}
		return out
	}
	ob, osrc := body(oldContent)
	nb, nsrc := body(newContent)
	if ob == nil && nb == nil {
		return nil, nil, false
	}
	before, after := parts(ob, osrc), parts(nb, nsrc)
	removed = map[string]bool{}
	names := map[string]bool{}
	for k := range before {
		names[k] = true
	}
	for k := range after {
		names[k] = true
	}
	for k := range names {
		if before[k] != after[k] {
			changed = append(changed, k)
			if _, still := after[k]; !still {
				removed[k] = true
			}
		}
	}
	sort.Strings(changed)
	return changed, removed, true
}

// describeAttrRule renders a rule's attribute limit for messages.
func describeAttrRule(r manifest.EditRule) string {
	s := "any attribute"
	if len(r.Attributes) > 0 {
		s = strings.Join(r.Attributes, ", ")
	}
	if len(r.Exclude) > 0 {
		s += fmt.Sprintf(" except %s", strings.Join(r.Exclude, ", "))
	}
	return s
}
