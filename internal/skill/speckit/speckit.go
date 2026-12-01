// Package speckit sets spec-kit up in a workspace: the skills that agents
// run, with the templates and the scripts of those.
package speckit

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/childenv"
	"github.com/opstruss/flow/internal/setup"
)

// Skills are the skills of spec-kit that the flow runs.
var Skills = []string{"speckit-specify", "speckit-plan", "speckit-tasks", "speckit-implement"}

// dirs are the folders of skills, by the kind of agent, which is how spec-kit
// names its integrations as well.
var dirs = map[string]string{"claude": ".claude/skills", "codex": ".agents/skills"}

// shared are the files of spec-kit that its skills need.
var shared = []string{".specify/scripts/bash/common.sh", ".specify/templates/spec-template.md",
	".specify/templates/plan-template.md", ".specify/templates/tasks-template.md"}

// integrationFile is where spec-kit keeps what it set up.
const integrationFile = ".specify/integration.json"

// Project is spec-kit in a workspace.
type Project struct {
	// Root is the folder of the workspace.
	Root string
}

// integration is what spec-kit keeps of itself.
type integration struct {
	Version   string   `json:"version"`
	Installed []string `json:"installed_integrations"`
}

// read reads what spec-kit keeps of itself, or nothing where it is not set
// up.
func (p Project) read() (in integration, err error) {
	b, err := os.ReadFile(filepath.Join(p.Root, integrationFile))
	if errors.Is(err, fs.ErrNotExist) {
		return in, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &in)
	}
	if err != nil {
		return in, fmt.Errorf("%s: %w", integrationFile, err)
	}
	return in, nil
}

// Version is the version of spec-kit that is set up, or "" when it does not
// say.
func (p Project) Version() (string, error) {
	in, err := p.read()
	return in.Version, err
}

// lacks are the files of a list that the workspace does not have.
func (p Project) lacks(files []string) ([]string, error) {
	var out []string
	for _, f := range files {
		switch _, err := os.Stat(filepath.Join(p.Root, f)); {
		case errors.Is(err, fs.ErrNotExist):
			out = append(out, f)
		case err != nil:
			return nil, err
		}
	}
	return out, nil
}

// skills are the files of the skills of a kind of agent.
func skills(kind string) []string {
	var out []string
	for _, s := range Skills {
		out = append(out, path.Join(dirs[kind], s, "SKILL.md"))
	}
	return out
}

// Step is a call of specify, and what it changes.
type Step struct {
	setup.Change
	args []string
}

// Plan finds out what specify has to do, so that agents of the kinds find
// the skills that the flow runs. What is there stays as it is: people change
// templates and skills.
func (p Project) Plan(kinds []string) ([]Step, error) {
	gone, err := p.lacks(shared)
	if err != nil {
		return nil, err
	}
	lack := map[string][]string{}
	for _, k := range kinds {
		if dirs[k] == "" {
			return nil, fmt.Errorf("spec-kit has no skills for agents of the kind %s", k)
		}
		if lack[k], err = p.lacks(skills(k)); err != nil {
			return nil, err
		}
	}
	none := len(gone) == 0 && !slices.ContainsFunc(kinds, func(k string) bool { return len(lack[k]) > 0 })
	if none || len(kinds) == 0 {
		return nil, nil
	}
	if _, err := exec.LookPath("specify"); err != nil {
		return nil, errors.New("the workspace lacks skills of spec-kit, and specify, which sets them up, is not in PATH: install it, as https://github.com/github/spec-kit says")
	}
	step := func(action, resource string, args ...string) Step {
		return Step{Change: setup.Change{Action: action, Resource: resource, To: args}, args: args}
	}
	install := func(kind string) Step {
		return step(setup.Create, "spec-kit for "+kind, "integration", "install", kind, "--script", "sh")
	}
	if _, err := os.Stat(filepath.Join(p.Root, ".specify")); errors.Is(err, fs.ErrNotExist) {
		// Nothing of it is there that --force could write over.
		steps := []Step{step(setup.Create, "spec-kit for "+kinds[0],
			"init", "--here", "--force", "--non-interactive", "--ignore-agent-tools", "--script", "sh", "--integration", kinds[0])}
		for _, k := range kinds[1:] {
			steps = append(steps, install(k))
		}
		return steps, nil
	}
	in, err := p.read()
	if err != nil {
		return nil, err
	}
	if len(in.Installed) == 0 {
		return nil, fmt.Errorf(".specify/ is there without %s, so specify cannot tell what it may write over: remove .specify/, or run specify init --here --force --integration %s there, which writes its templates anew",
			integrationFile, kinds[0])
	}
	var steps []Step
	for _, k := range kinds {
		files := lack[k]
		if len(steps) == 0 && len(gone) > 0 && slices.Contains(in.Installed, k) {
			// The files that are shared come back with one that is installed.
			files = slices.Concat(files, gone)
		}
		switch {
		case !slices.Contains(in.Installed, k) && len(files) > 0:
			steps = append(steps, install(k))
		case len(files) > 0:
			steps = append(steps, step(setup.Update, "spec-kit for "+k+": "+strings.Join(files, ", "), "integration", "upgrade", k, "--script", "sh"))
		}
	}
	return steps, nil
}

// Run runs a step.
func (p Project) Run(ctx context.Context, s Step) error {
	cmd := exec.CommandContext(ctx, "specify", s.args...)
	cmd.Dir = p.Root
	cmd.Env = append(childenv.Environ(), "NO_COLOR=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("specify %s: %w\n%s", strings.Join(s.args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}

// Check says what agents of the kinds lack still.
func (p Project) Check(kinds []string) error {
	files := slices.Clone(shared)
	for _, k := range kinds {
		files = append(files, skills(k)...)
	}
	gone, err := p.lacks(files)
	if err != nil {
		return err
	}
	if len(gone) > 0 {
		return fmt.Errorf("specify left no %s", strings.Join(gone, ", "))
	}
	return nil
}
