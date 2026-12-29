package iac

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// EnginesEnv lists the engines this TowerCrane offers, comma-separated. The
// backend's image is built with the same list (see Dockerfile).
const EnginesEnv = "TOWERCRANE_ENGINES"

// DefaultEngines is the list when EnginesEnv is not set.
const DefaultEngines = "opentofu,terragrunt"

// engine is one tool an installation can offer.
type engine struct {
	name   string // in EnginesEnv
	label  string // in messages
	binary string
	// wrapper: it drives another engine, so it can't be the only one.
	wrapper bool
	// unlisted: it works if whoever installs TowerCrane brings the binary
	// and enables it, but TowerCrane neither ships nor suggests it.
	unlisted bool
}

// engines are the known ones. A new engine starts here and in
// Dockerfile.
var engines = []engine{
	{name: "opentofu", label: "OpenTofu", binary: "tofu"},
	{name: "terraform", label: "Terraform", binary: "terraform", unlisted: true},
	{name: "terragrunt", label: "Terragrunt", binary: "terragrunt", wrapper: true},
}

// Engines is a validated list of engine names.
type Engines []string

func (e Engines) String() string { return strings.Join(e, ",") }

// Binaries are the ones these engines need.
func (e Engines) Binaries() []string {
	var out []string
	for _, known := range engines {
		if slices.Contains(e, known.name) {
			out = append(out, known.binary)
		}
	}
	return out
}

// EnginesFromEnv reads EnginesEnv.
func EnginesFromEnv() (Engines, error) {
	list, err := ParseEngines(envOr(EnginesEnv, DefaultEngines))
	if err != nil {
		return nil, fmt.Errorf("%s=%q: %w", EnginesEnv, os.Getenv(EnginesEnv), err)
	}
	return list, nil
}

// ParseEngines validates a comma-separated list. An unknown name is an error
// (a typo must not silently leave an engine out), and so is a list with
// nothing that can run on its own.
func ParseEngines(list string) (Engines, error) {
	var out Engines
	standalone := false
	for _, name := range strings.Split(list, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || slices.Contains(out, name) {
			continue
		}
		i := slices.IndexFunc(engines, func(e engine) bool { return e.name == name })
		if i < 0 {
			return nil, fmt.Errorf("unknown engine %q: use %s", name, engineNames(true))
		}
		standalone = standalone || !engines[i].wrapper
		out = append(out, name)
	}
	if !standalone {
		return nil, fmt.Errorf("%s is needed (Terragrunt runs on top of it)", engineNames(false))
	}
	return out, nil
}

// missing returns the label and name of the first binary the list leaves out.
func (e Engines) missing(binaries []string) (engine, bool) {
	for _, known := range engines {
		if slices.Contains(binaries, known.binary) && !slices.Contains(e, known.name) {
			return known, true
		}
	}
	return engine{}, false
}

func engineNames(wrappers bool) string {
	var names []string
	for _, e := range engines {
		if !e.unlisted && (wrappers || !e.wrapper) {
			names = append(names, e.name)
		}
	}
	return strings.Join(names, ", ")
}

// checkEnabled refuses binaries of engines this installation doesn't offer.
func checkEnabled(binaries []string) error {
	enabled, err := EnginesFromEnv()
	if err != nil {
		return err
	}
	if e, ok := enabled.missing(binaries); ok {
		hint := "the Application can use another engine"
		if !e.unlisted {
			hint = fmt.Sprintf("whoever runs it can add %q to the list, or %s", e.name, hint)
		}
		return fmt.Errorf("%s is not enabled in this TowerCrane (%s=%s): %s", e.label, EnginesEnv, enabled, hint)
	}
	return nil
}
