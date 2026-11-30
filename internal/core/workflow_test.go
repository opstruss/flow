package core

import (
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/config"
)

func TestBuiltIn(t *testing.T) {
	cfg := fullConfig(t, func(c *config.Config) {
		c.Roles["qa"] = &config.Role{Code: "read", Gets: []string{"issue"}}
		c.Stages = append(c.Stages, &config.Stage{Name: "qa", Queue: "ready_qa", Role: "qa", Pass: "done"},
			&config.Stage{Name: "design", Queue: "x", Role: "planner", Settings: "plan", Pass: "y"})
		c.Types["hotfix"] = &config.Type{Prefix: "fix", Base: "bug"}
		c.Types["story"] = &config.Type{Prefix: "feat", Base: "feature"}
	})
	docs := map[string]bool{"issue": true, "spec": true, "plan": true, "tasks": true}
	cases := []struct {
		stage string
		edit  func(in *WorkflowInput)
		want  string
	}{
		{"plan", nil, "specify(speckit-specify → spec.md), plan(speckit-plan → plan.md), tasks(speckit-tasks → tasks.md, the result)"},
		{"plan", func(in *WorkflowInput) { in.Base = "bug" }, "plan(bug.md → spec.md, plan.md, tasks.md, the result)"},
		{"plan", func(in *WorkflowInput) { in.Base, in.Planned = "bug", true }, "replan(replan.md → spec.md, plan.md, tasks.md, the result)"},
		{"design", nil, "specify(speckit-specify"},
		{"plan_review", nil, "review(plan_review.md → the result)"},
		{"dev", nil, "implement(speckit-implement → the result), check"},
		{"dev", func(in *WorkflowInput) { in.Documents = map[string]bool{"issue": true} }, "implement(implement.md → the result), check"},
		{"rework", nil, "rework(rework.md → the result), check"},
		{"review", nil, "review(review.md → the result)"},
		{"qa", nil, "error: the stage qa has no built-in workflow: write prompts/qa.md"},
		{"merge", nil, "resolve(resolve.md → the result), check, merge"},
		{"merge", func(in *WorkflowInput) { in.Prompts = func(name string) bool { return name == "merge" } }, "resolve(merge.md → the result), check, merge"},
		// A prompt of the workspace with the name of the stage.
		{"qa", func(in *WorkflowInput) { in.Prompts = func(name string) bool { return name == "qa" } }, "qa(qa.md → the result)"},
		{"dev", func(in *WorkflowInput) { in.Prompts = func(name string) bool { return name == "dev" } }, "dev(dev.md → the result), check"},
	}
	for _, c := range cases {
		in := WorkflowInput{Config: cfg, Stage: (&configView{cfg}).stage(c.stage), Base: "feature", Documents: docs, Prompts: func(string) bool { return false }}
		if c.edit != nil {
			c.edit(&in)
		}
		w, err := BuiltIn(in)
		var parts []string
		for _, s := range w.Steps {
			what := s.Skill
			if s.Prompt != "" {
				what += s.Prompt + ".md"
			}
			leaves := append([]string{}, s.Files...)
			if s.Result {
				leaves = append(leaves, "the result")
			}
			parts = append(parts, s.ID+"("+what+" → "+strings.Join(leaves, ", ")+")")
			if !IsStepID(s.ID) || s.Files == nil {
				t.Errorf("step %+v", s)
			}
		}
		if w.Check {
			parts = append(parts, "check")
		}
		if w.Merge {
			parts = append(parts, "merge")
		}
		got := strings.Join(parts, ", ")
		if err != nil {
			got = "error: " + err.Error()
		}
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: got %s, want %s", c.stage, got, c.want)
		}
	}
	// The result comes from the last step, whatever the stage.
	for _, st := range cfg.Stages {
		w, err := BuiltIn(WorkflowInput{Config: cfg, Stage: st, Documents: docs, Prompts: func(string) bool { return false }})
		if err == nil && !w.Steps[len(w.Steps)-1].Result {
			t.Errorf("%s: %+v", st.Name, w)
		}
	}
	for typ, want := range map[string]string{"": "feature", "feature": "feature", "bug": "bug", "chore": "feature", "hotfix": "bug", "story": "feature"} {
		if got := Base(cfg, typ); got != want {
			t.Errorf("%q: %s", typ, got)
		}
	}
}
