package core

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
)

var now = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func fullConfig(t *testing.T, edit func(c *config.Config)) *config.Config {
	t.Helper()
	b, err := os.ReadFile("../config/testdata/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.LoadYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(c)
	}
	return c
}

// issue is an issue of the team ENG with the label flow:run.
func issue(key, state string) Issue {
	return Issue{Key: key, Team: "ENG", State: state, StateType: "started", Flow: FlowRun}
}

func input(t *testing.T, issues ...Issue) Input {
	return Input{Config: fullConfig(t, nil), Issues: issues, Claims: map[string]Claim{}, Records: map[string]Record{},
		Stopped: map[string]bool{}, Paused: map[string]bool{}, Runs: map[string]RunState{}, Folders: map[string]bool{},
		Documents: func(string) map[string]bool { return map[string]bool{"spec": true, "plan": true, "tasks": true} },
		Fresh:     true, Now: now}
}

// summary writes the actions as kind:issue[:stage], for comparing.
func summary(acts []Action) []string {
	var s []string
	for _, a := range acts {
		v := string(a.Kind) + ":" + a.Issue
		if a.Stage != "" {
			v += ":" + a.Stage
		}
		s = append(s, v)
	}
	return s
}

func find(t *testing.T, acts []Action, issue string, kind Kind) Action {
	t.Helper()
	for _, a := range acts {
		if a.Issue == issue && a.Kind == kind {
			return a
		}
	}
	t.Fatalf("no %s of %s in %v", kind, issue, summary(acts))
	return Action{}
}

func claim(stage, state, run string) Claim {
	return Claim{V: ClaimVersion, Stage: stage, Workflow: "builtin", Attempt: 1, Run: run, State: state, Started: now.Add(-time.Hour), Worker: "ctx_1"}
}

// TestTable has one case for each row of the reconcile table of dispatch.
func TestTable(t *testing.T) {
	cases := []struct {
		name string
		in   func(t *testing.T) Input
		want []string
	}{
		{"1 run alive in the expected state", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunAlive
			return in
		}, []string{"leave:ENG-1:dev"}},
		{"1 also when a person took the label off", func(t *testing.T) Input {
			is := issue("ENG-1", "in_progress")
			is.Flow = FlowOff
			in := input(t, is)
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunAlive
			return in
		}, []string{"leave:ENG-1:dev"}},
		{"1 the move of the stage itself", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			c := claim("dev", "ready_to_dev", "r1")
			c.Target = "in_progress"
			in.Claims["ENG-1"] = c
			in.Runs["r1"] = RunAlive
			return in
		}, []string{"leave:ENG-1:dev"}},
		{"1 a new claim waits for its run", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "ready_to_dev"))
			c := claim("dev", "ready_to_dev", "")
			c.Started = now.Add(-time.Minute)
			in.Claims["ENG-1"] = c
			return in
		}, []string{"leave:ENG-1:dev"}},
		{"2 the issue moved while the run lives", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "todo"))
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunAlive
			return in
		}, []string{"cancel:ENG-1:dev"}},
		{"3 the stage got where it went", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "ready_review"))
			c := claim("dev", "in_progress", "r1")
			c.Target = "ready_review"
			in.Claims["ENG-1"] = c
			in.Runs["r1"] = RunDead
			return in
		}, []string{"drop:ENG-1:dev"}},
		{"4 the run is gone and the label too", func(t *testing.T) Input {
			is := issue("ENG-1", "in_progress")
			is.Flow = FlowStopped
			in := input(t, is)
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunDead
			return in
		}, []string{"release:ENG-1:dev"}},
		{"4 the run is gone and the issue moved", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "todo"))
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunDead
			return in
		}, []string{"release:ENG-1:dev"}},
		{"4 the issue is gone", func(t *testing.T) Input {
			in := input(t)
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunDead
			return in
		}, []string{"release:ENG-1:dev"}},
		{"5 the run is gone and the issue waits", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunDead
			return in
		}, []string{"resume:ENG-1:dev"}},
		{"5 a claim whose run never came", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "ready_to_dev"))
			in.Claims["ENG-1"] = claim("dev", "ready_to_dev", "")
			return in
		}, []string{"resume:ENG-1:dev"}},
		{"6 the folder of an issue that is done", func(t *testing.T) Input {
			is := issue("ENG-1", "done")
			is.StateType, is.Flow = "completed", FlowOff
			in := input(t, is)
			in.Folders["ENG-1"] = true
			return in
		}, []string{"cleanup:ENG-1"}},
		{"6 the folder of an issue that is gone or in another team", func(t *testing.T) Input {
			other := issue("ENG-2", "inbox")
			other.Team = "OPS"
			gone := issue("ENG-3", "inbox")
			gone.Gone = true
			in := input(t, other, gone)
			in.Folders["ENG-1"], in.Folders["ENG-2"], in.Folders["ENG-3"] = true, true, true
			return in
		}, []string{"cleanup:ENG-1", "cleanup:ENG-2", "cleanup:ENG-3"}},
		{"7 run again after a stop", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "inbox"))
			in.Stopped["ENG-1"] = true
			return in
		}, []string{"reinstall:ENG-1", "claim:ENG-1:plan"}},
		{"8 a working state without a claim goes on with the last stage", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			in.Records["ENG-1"] = Record{V: 1, Stage: "rework", Attempts: map[string]int{"dev": 1, "rework": 2}}
			return in
		}, []string{"continue:ENG-1:rework"}},
		{"8 without history, the stage that owns the state", func(t *testing.T) Input {
			return input(t, issue("ENG-1", "in_progress"))
		}, []string{"continue:ENG-1:dev"}},
		{"9 blocked", func(t *testing.T) Input {
			is := issue("ENG-1", "inbox")
			is.BlockedBy = []string{"ENG-7"}
			return input(t, is)
		}, []string{"blocked:ENG-1"}},
		{"9 blocked in a circle", func(t *testing.T) Input {
			a, b := issue("ENG-1", "inbox"), issue("ENG-2", "inbox")
			a.BlockedBy, b.BlockedBy = []string{"ENG-2"}, []string{"ENG-1"}
			return input(t, a, b)
		}, []string{"stop:ENG-1", "stop:ENG-2"}},
		{"10 a queue", func(t *testing.T) Input {
			return input(t, issue("ENG-1", "inbox"))
		}, []string{"claim:ENG-1:plan"}},
		{"11 without the label, stopped, or in a state of people", func(t *testing.T) Input {
			off, stopped := issue("ENG-1", "inbox"), issue("ENG-2", "inbox")
			off.Flow, stopped.Flow = FlowOff, FlowStopped
			return input(t, off, stopped, issue("ENG-3", "todo"), issue("ENG-4", "merge_approval"), issue("ENG-5", ""))
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := summary(Plan(c.in(t)))
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestClaim(t *testing.T) {
	in := input(t, issue("ENG-1", "inbox"))
	a := find(t, Plan(in), "ENG-1", NewClaim)
	want := config.Resolved{Agent: "claude", Kind: "claude", Model: "opus", Effort: "high"}
	if a.Settings != want || a.Workflow != "builtin" || a.Attempt != 1 || a.State != "inbox" {
		t.Errorf("got %+v", a)
	}
	// A profile, and a type with a workflow of its own; a stage claimed
	// again from its queue is a new attempt.
	dev := issue("ENG-2", "ready_to_dev")
	dev.Type, dev.Profile = "chore", "deep"
	in = input(t, dev)
	in.Records["ENG-2"] = Record{V: 1, Stage: "dev", Attempts: map[string]int{"dev": 2}}
	a = find(t, Plan(in), "ENG-2", NewClaim)
	if a.Settings.Model != "opus" || a.Settings.Effort != "high" || a.Workflow != "dev-chore" || a.Attempt != 3 {
		t.Errorf("got %+v", a)
	}
	// A stage that continues goes on with the attempt that was cut off.
	in = input(t, issue("ENG-3", "in_progress"))
	in.Records["ENG-3"] = Record{V: 1, Stage: "dev", Attempts: map[string]int{"dev": 2}}
	if a := find(t, Plan(in), "ENG-3", Continue); a.Attempt != 2 {
		t.Errorf("got %+v", a)
	}
}

// TestOrder claims from the lowest stage first, then by priority, while
// there is room.
func TestOrder(t *testing.T) {
	plan, review, dev := issue("ENG-1", "inbox"), issue("ENG-2", "ready_review"), issue("ENG-3", "ready_to_dev")
	plan.Priority, review.Priority, dev.Priority = 1, 4, 2
	urgent, none := issue("ENG-4", "inbox"), issue("ENG-5", "inbox")
	urgent.Priority = 1
	in := input(t, plan, review, dev, urgent, none, issue("ENG-6", "in_progress"), issue("ENG-9", "merging"))
	in.Claims["ENG-9"] = claim("merge", "merging", "r9")
	in.Runs["r9"] = RunAlive
	in.Config.Limits.ActiveIssues = 4
	got := summary(Plan(in))
	want := []string{"leave:ENG-9:merge", "continue:ENG-6:dev", "claim:ENG-2:review", "claim:ENG-3:dev",
		"hold:ENG-1:plan", "hold:ENG-4:plan", "hold:ENG-5:plan"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	in.Config.Limits.ActiveIssues = 7
	got = summary(Plan(in))
	if want := []string{"claim:ENG-1:plan", "claim:ENG-4:plan", "claim:ENG-5:plan"}; !slices.Equal(got[len(got)-3:], want) {
		t.Errorf("by priority within a stage: %v", got)
	}
}

func TestOtherwise(t *testing.T) {
	in := input(t, issue("ENG-1", "ready_to_dev"))
	in.Documents = func(string) map[string]bool { return map[string]bool{"spec": true} }
	a := find(t, Plan(in), "ENG-1", Otherwise)
	if a.To != "inbox" || a.Reason != "specs/ENG-1/ lacks plan, tasks" {
		t.Errorf("got %+v", a)
	}
	// A type whose requires is empty starts without them.
	in.Config.Types["chore"].Requires = &[]string{}
	in.Issues[0].Type = "chore"
	find(t, Plan(in), "ENG-1", NewClaim)
}

func TestStops(t *testing.T) {
	typ, prof := issue("ENG-1", "inbox"), issue("ENG-2", "inbox")
	typ.Type, prof.Profile = "story", "fast"
	in := input(t, typ, prof)
	acts := Plan(in)
	if a := find(t, acts, "ENG-1", Stop); !strings.Contains(a.Reason, "type:story") {
		t.Errorf("got %+v", a)
	}
	if a := find(t, acts, "ENG-2", Stop); !strings.Contains(a.Reason, "profile:fast") {
		t.Errorf("got %+v", a)
	}
	in = input(t, issue("ENG-3", "ready_to_dev"))
	in.Config.Stages[2].Gate = &config.Gate{Role: "planner", Workflow: "triage"}
	if a := find(t, Plan(in), "ENG-3", Stop); !strings.Contains(a.Reason, "gate") {
		t.Errorf("got %+v", a)
	}
}

func TestHold(t *testing.T) {
	in := input(t, issue("ENG-1", "inbox"))
	in.Paused["claude"] = true
	if a := find(t, Plan(in), "ENG-1", Hold); !strings.Contains(a.Reason, "claude") {
		t.Errorf("got %+v", a)
	}
	in = input(t, issue("ENG-1", "inbox"))
	in.Fresh = false
	if a := find(t, Plan(in), "ENG-1", Hold); !strings.Contains(a.Reason, "opstruss up -d") {
		t.Errorf("got %+v", a)
	}
}
