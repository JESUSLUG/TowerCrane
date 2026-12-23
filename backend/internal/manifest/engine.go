package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"gopkg.in/yaml.v3"
)

// checkEngine validates an engine name in a manifest ("" is the default).
func checkEngine(name string) error {
	switch name {
	case "", EngineOpenTofu, EngineTerraform:
		return nil
	case "terragrunt":
		return fmt.Errorf(`"terragrunt" is not set here: it is used when source.path has a terragrunt.hcl; this is the engine it drives (the default is "opentofu")`)
	}
	return fmt.Errorf(`unknown engine %q (the default is "opentofu")`, name)
}

// engineDefault is what the Project manifest says about the engine.
type engineDefault struct {
	file   string // the Project manifest ("" without one)
	engine string // spec.engine ("" when not set)
	err    error  // it can't be trusted: nothing may inherit it
}

// projectEngine reads spec.engine of the Project manifest among paths. It is
// lenient about the rest of that manifest (FindProject validates it), so an
// unrelated mistake there never changes which engine runs.
func projectEngine(files map[string]string, paths []string) engineDefault {
	var d engineDefault
	for _, p := range paths {
		if kindOf([]byte(files[p])) != KindProject {
			continue
		}
		var m struct {
			Spec struct {
				Engine string `yaml:"engine"`
			} `yaml:"spec"`
		}
		err := yaml.Unmarshal([]byte(files[p]), &m)
		if err == nil {
			err = checkEngine(m.Spec.Engine)
		}
		if err != nil {
			return engineDefault{file: p, err: fmt.Errorf("%s: spec.engine: %w", p, err)}
		}
		if d.file != "" && d.engine != m.Spec.Engine {
			return engineDefault{file: p, err: fmt.Errorf("%s: spec.engine: %s is a Project too, with another engine", p, d.file)}
		}
		d.file, d.engine = p, m.Spec.Engine
	}
	return d
}

// applyTo gives the Application the project's engine unless it sets its own.
// With an invalid project engine the Application is refused: falling back to
// the default could run another engine on its state.
func (d engineDefault) applyTo(a *Application) error {
	if d.file == "" || a.Spec.Source.Engine != "" {
		return nil
	}
	if d.err != nil {
		return fmt.Errorf("%s: Application %q takes its engine from the project, which is invalid (%w)", a.File, a.Metadata.Name, d.err)
	}
	a.ProjectFile = d.file
	if d.engine != "" {
		a.Spec.Source.Engine = d.engine
		sum := sha256.Sum256([]byte(a.Hash + "\nengine=" + d.engine))
		a.Hash = "sha256:" + hex.EncodeToString(sum[:])
	}
	return nil
}

// ProjectEngine is the engine a Project manifest gives its Applications.
func ProjectEngine(content string) (string, error) {
	d := projectEngine(map[string]string{"": content}, []string{""})
	if d.err != nil {
		return "", d.err
	}
	if kindOf([]byte(content)) != KindProject {
		return "", fmt.Errorf("not a Project manifest")
	}
	if d.engine == "" {
		return EngineOpenTofu, nil
	}
	return d.engine, nil
}
