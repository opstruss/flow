package core

import (
	"fmt"
	"slices"

	"github.com/opstruss/flow/internal/config"
)

// WorkStep is a step of a built-in workflow, as a workflow of a workspace
// writes one.
type WorkStep struct {
	ID string `json:"id"`
	// Skill is the skill that the step runs, or Prompt its prompt.
	Skill  string `json:"skill"`
	Prompt string `json:"prompt"`
	// Files are what it must leave in specs/<issue>/.
	Files []string `json:"files"`
	// Result is true for a step that writes the result of the stage, and
	// false for one that other steps go on from.
	Result bool `json:"result"`
}

// Workflow is the built-in workflow of a stage.
type Workflow struct {
	Steps []WorkStep `json:"steps"`
	// Check is true when the checks of the repositories come after them.
	Check bool `json:"check"`
	// Merge is true for a stage that merges: the steps are those for a
	// conflict, when there is one.
	Merge bool `json:"merge"`
}

// WorkflowInput is what the built-in workflow of a stage depends on.
type WorkflowInput struct {
	Config *config.Config
	Stage  *config.Stage
	// Base is the built-in workflow that the type of the issue follows.
	Base string
	// Planned is true for a stage that plans an issue that has a plan.
	Planned bool
	// Documents are the documents that the role was given.
	Documents map[string]bool
	// Prompts reports whether the workspace has prompts/<name>.md.
	Prompts func(name string) bool
}

// Base is the built-in workflow that a type of issue follows, for an issue
// with the type, or with "" for the default one.
func Base(cfg *config.Config, typ string) string {
	if typ == "" {
		typ = cfg.Defaults.Type
	}
	if t := cfg.Types[typ]; t != nil && t.Base != "" {
		return t.Base
	}
	for _, w := range config.Workflows {
		if w == typ {
			return w
		}
	}
	return config.Workflows[0]
}

// BuiltIn is the built-in workflow of a stage. Stages are data, so it comes
// from what the stage is, and not from its name: whether it plans, writes
// code, and reviews. A prompt of the workspace with the name of the stage
// comes before all of that.
func BuiltIn(in WorkflowInput) (Workflow, error) {
	st, role := in.Stage, in.Config.Roles[in.Stage.Role]
	prompt := func(id, prompt string, files ...string) WorkStep {
		return WorkStep{ID: id, Prompt: prompt, Files: append([]string{}, files...), Result: true}
	}
	one := func(s WorkStep) Workflow { return Workflow{Steps: []WorkStep{s}, Check: role.Code == "write"} }
	switch {
	case st.Kind == "merge":
		name := "resolve"
		if in.Prompts(st.Name) {
			name = st.Name
		}
		w := one(prompt("resolve", name))
		w.Merge = true
		return w, nil
	case in.Prompts(st.Name):
		return one(prompt(st.Name, st.Name)), nil
	case st.SettingsName() == "plan" && in.Planned:
		return one(prompt("replan", "replan", "spec.md", "plan.md", "tasks.md")), nil
	case st.SettingsName() == "plan" && in.Base == "bug":
		return one(prompt("plan", "bug", "spec.md", "plan.md", "tasks.md")), nil
	case st.SettingsName() == "plan":
		return Workflow{Steps: []WorkStep{
			{ID: "specify", Skill: "speckit-specify", Files: []string{"spec.md"}},
			{ID: "plan", Skill: "speckit-plan", Files: []string{"plan.md"}},
			{ID: "tasks", Skill: "speckit-tasks", Files: []string{"tasks.md"}, Result: true},
		}}, nil
	case role.Code == "write" && reworks(in.Config, st):
		return one(prompt("rework", "rework")), nil
	case role.Code == "write" && in.Documents["plan"] && in.Documents["tasks"]:
		return one(WorkStep{ID: "implement", Skill: "speckit-implement", Files: []string{}, Result: true}), nil
	case role.Code == "write":
		return one(prompt("implement", "implement")), nil
	case can(role, "review"):
		return one(prompt("review", "review")), nil
	case st.Fail != "" && (slices.Contains(role.Gets, "spec") || slices.Contains(role.Gets, "plan")):
		return one(prompt("review", "plan_review")), nil
	}
	return Workflow{}, fmt.Errorf("the stage %s has no built-in workflow: write prompts/%s.md, which is its one step, or a workflow in workflows/ that its types name", st.Name, st.Name)
}

// reworks reports whether a stage takes the issues that another one
// rejects.
func reworks(cfg *config.Config, st *config.Stage) bool {
	return slices.ContainsFunc(cfg.Stages, func(s *config.Stage) bool { return s.Fail == st.Queue })
}

func can(role *config.Role, action string) bool {
	_, ok := role.Can[action]
	return ok
}
