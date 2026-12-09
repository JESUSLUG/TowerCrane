package tfmap

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// CodeBackend is the backend a root module declares in a
// `terraform { backend "<type>" { ... } }` (or `cloud { }`) block.
type CodeBackend struct {
	// Type is the backend type ("s3", ...), "cloud" for a cloud block, or
	// "" when the module declares none (local state).
	Type string
	// File is where it is declared.
	File string
	// Empty: the block sets nothing (`backend "s3" {}`), so its settings
	// must come from -backend-config (spec.state).
	Empty bool
}

// isOverrideFile reports Terraform's override files (override.tf,
// *_override.tf): what they declare replaces the module's own.
func isOverrideFile(p string) bool {
	base := strings.TrimSuffix(path.Base(p), ".tf")
	return base == "override" || strings.HasSuffix(base, "_override")
}

// FindBackend reads the backend of the root module in dir: its .tf files,
// not its subdirectories (modules can't declare one). A backend in an
// override file replaces the module's. TowerCrane doesn't read .tf.json
// files, so a backend declared in one isn't seen. files maps repository
// paths to contents.
func FindBackend(files map[string]string, dir string) (CodeBackend, error) {
	dir = path.Clean(dir)
	var names []string
	for p := range files {
		if strings.HasSuffix(p, ".tf") && path.Dir(p) == dir {
			names = append(names, p)
		}
	}
	// Regular files first, then override files (in name order, as
	// Terraform applies them).
	sort.Slice(names, func(i, j int) bool {
		if oi, oj := isOverrideFile(names[i]), isOverrideFile(names[j]); oi != oj {
			return !oi
		}
		return names[i] < names[j]
	})
	var found CodeBackend
	for _, p := range names {
		backends, err := fileBackends(p, files[p])
		if err != nil {
			return CodeBackend{}, err
		}
		for _, b := range backends {
			if found.Type != "" && !isOverrideFile(p) {
				return CodeBackend{}, fmt.Errorf("%s: a second backend (%s) besides the one in %s", p, b.Type, found.File)
			}
			found = b
		}
	}
	return found, nil
}

// fileBackends lists the backend (or cloud) blocks of one file.
func fileBackends(p, content string) ([]CodeBackend, error) {
	f, diags := hclsyntax.ParseConfig([]byte(content), p, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("%s: %s", p, diags.Error())
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, nil
	}
	var out []CodeBackend
	for _, b := range body.Blocks {
		if b.Type != "terraform" {
			continue
		}
		for _, inner := range b.Body.Blocks {
			empty := len(inner.Body.Attributes) == 0 && len(inner.Body.Blocks) == 0
			switch {
			case inner.Type == "backend" && len(inner.Labels) == 1:
				out = append(out, CodeBackend{Type: inner.Labels[0], File: p, Empty: empty})
			case inner.Type == "cloud":
				out = append(out, CodeBackend{Type: "cloud", File: p, Empty: empty})
			}
		}
	}
	return out, nil
}
