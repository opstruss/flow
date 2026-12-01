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

// issue is an issue of the workspace with the label flow:run.
func issue(key, state string) Issue {
	return Issue{Key: key, State: state, StateType: "started", Flow: FlowRun}
}

func input(t *testing.T, issues ...Issue) Input {
	return Input{Config: fullConfig(t, nil), Issues: issues, Memory: ReadMemory(nil),
		Runs: map[string]RunState{}, Folders: map[string]bool{},
		Documents: func(string) map[string]bool { return map[string]bool{"spec": true, "plan": true, "tasks": true} },
		Now:       now}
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

// told is the mark of an issue that stopped, and says so.
func told(key string) Stopped { return Stopped{V: 1, Issue: key, Told: true} }

func claim(stage, state, run string) Claim {
	return Claim{V: MemoryVersion, Stage: stage, Workflow: "builtin", Attempt: 1, Run: run, State: state, Started: now.Add(-time.Hour), Worker: "ctx_1"}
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
		{"1 a new claim whose run is not known cannot be cancelled", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "todo"))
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
		{"2 the issue is gone while the run lives", func(t *testing.T) Input {
			in := input(t)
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
		{"5 a person cancelled the run", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			in.Runs["r1"] = RunCancelled
			return in
		}, []string{"stop:ENG-1:dev"}},
		{"5 a claim whose run never came", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "ready_to_dev"))
			in.Claims["ENG-1"] = claim("dev", "ready_to_dev", "")
			return in
		}, []string{"resume:ENG-1:dev"}},
		{"5 at the limit of resumes", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			c := claim("dev", "in_progress", "r1")
			c.Resumes = 3
			in.Claims["ENG-1"] = c
			in.Runs["r1"] = RunDead
			return in
		}, []string{"stop:ENG-1:dev"}},
		{"5 the end of the daemon has no limit", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			c := claim("dev", "in_progress", "r1")
			c.Resumes = 3
			in.Claims["ENG-1"] = c
			in.Runs["r1"] = RunCut
			return in
		}, []string{"resume:ENG-1:dev"}},
		{"6 the folder of an issue that is done", func(t *testing.T) Input {
			is := issue("ENG-1", "done")
			is.StateType, is.Flow = "completed", FlowOff
			in := input(t, is)
			in.Folders["ENG-1"] = true
			return in
		}, []string{"cleanup:ENG-1"}},
		{"6 the folder of an issue that the tracker leaves out", func(t *testing.T) Input {
			in := input(t, issue("ENG-2", "todo"))
			in.Folders["ENG-1"], in.Folders["ENG-2"] = true, true
			return in
		}, []string{"cleanup:ENG-1"}},
		{"6 what kv keeps of an issue without a folder", func(t *testing.T) Input {
			is := issue("ENG-1", "canceled")
			is.StateType, is.Flow = "canceled", FlowOff
			in := input(t, is)
			in.Records["ENG-1"] = Record{V: 1, Issue: "ENG-1"}
			in.Stopped["ENG-2"] = Stopped{V: 1, Issue: "ENG-2"}
			return in
		}, []string{"cleanup:ENG-1", "cleanup:ENG-2"}},
		{"6 not the folder of an issue in another project", func(t *testing.T) Input {
			is := issue("ENG-1", "in_progress")
			is.Outside = true
			in := input(t, is)
			in.Folders["ENG-1"] = true
			return in
		}, nil},
		{"4 the run is gone and the issue is in another project", func(t *testing.T) Input {
			is := issue("ENG-1", "in_progress")
			is.Outside = true
			in := input(t, is)
			in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
			return in
		}, []string{"release:ENG-1:dev"}},
		{"7 run again after a stop", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "inbox"))
			in.Stopped["ENG-1"] = told("ENG-1")
			return in
		}, []string{"reinstall:ENG-1", "claim:ENG-1:plan"}},
		{"7 not while the stop was cut off", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "inbox"))
			in.Stopped["ENG-1"] = Stopped{V: 1, Issue: "ENG-1", Stage: "plan", Reason: "no"}
			return in
		}, []string{"stop:ENG-1:plan"}},
		{"8 a working state without a claim goes on with the last stage", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "in_progress"))
			in.Records["ENG-1"] = Record{V: 1, Stage: "rework", Attempts: map[string]int{"dev": 1, "rework": 2}}
			return in
		}, []string{"continue:ENG-1:rework"}},
		{"8 without history, the stage that owns the state", func(t *testing.T) Input {
			return input(t, issue("ENG-1", "in_progress"))
		}, []string{"continue:ENG-1:dev"}},
		{"8 a stage that stopped in its queue, which it has no state besides", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "plan_review"))
			in.Records["ENG-1"] = Record{V: 1, Stage: "plan_review", Attempts: map[string]int{"plan_review": 2}}
			m := told("ENG-1")
			m.Stage = "plan_review"
			in.Stopped["ENG-1"] = m
			return in
		}, []string{"reinstall:ENG-1", "continue:ENG-1:plan_review"}},
		{"10 not when its result was judged", func(t *testing.T) Input {
			in := input(t, issue("ENG-1", "plan_review"))
			in.Records["ENG-1"] = Record{V: 1, Stage: "plan_review", Attempts: map[string]int{"plan_review": 2}, Judged: "judged plan_review 2"}
			m := told("ENG-1")
			m.Stage = "plan_review"
			in.Stopped["ENG-1"] = m
			return in
		}, []string{"reinstall:ENG-1", "claim:ENG-1:plan_review"}},
		{"9 blocked", func(t *testing.T) Input {
			is := issue("ENG-1", "inbox")
			is.BlockedBy = []string{"ENG-7"}
			return input(t, is)
		}, []string{"blocked:ENG-1:plan"}},
		{"9 blocked in a circle", func(t *testing.T) Input {
			a, b := issue("ENG-1", "inbox"), issue("ENG-2", "inbox")
			a.BlockedBy, b.BlockedBy = []string{"ENG-2"}, []string{"ENG-1"}
			return input(t, a, b)
		}, []string{"stop:ENG-1:plan", "stop:ENG-2:plan"}},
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
}

// TestResumes counts the resumes of an attempt, from its claim and, when
// that is gone, from the record of the issue.
func TestResumes(t *testing.T) {
	in := input(t, issue("ENG-1", "in_progress"))
	c := claim("dev", "in_progress", "r1")
	c.Attempt, c.Resumes = 2, 2
	in.Claims["ENG-1"] = c
	in.Runs["r1"] = RunDead
	if a := find(t, Plan(in), "ENG-1", Resume); a.Attempt != 2 || a.Resumes != 3 || a.State != "in_progress" {
		t.Errorf("got %+v", a)
	}
	// The end of the daemon, and a run that opstruss does not keep any
	// more, do not count.
	in.Runs["r1"] = RunCut
	if a := find(t, Plan(in), "ENG-1", Resume); a.Resumes != 2 {
		t.Errorf("got %+v", a)
	}
	delete(in.Runs, "r1")
	if a := find(t, Plan(in), "ENG-1", Resume); a.Resumes != 2 {
		t.Errorf("got %+v", a)
	}
	// A stage that continues goes on with the attempt that was cut off.
	in = input(t, issue("ENG-3", "in_progress"))
	in.Records["ENG-3"] = Record{V: 1, Stage: "dev", Attempts: map[string]int{"dev": 2}, Resumes: map[string]int{"dev": 1}}
	if a := find(t, Plan(in), "ENG-3", Continue); a.Attempt != 2 || a.Resumes != 2 {
		t.Errorf("got %+v", a)
	}
	in.Records["ENG-3"].Resumes["dev"] = 3
	if a := find(t, Plan(in), "ENG-3", Stop); !strings.Contains(a.Reason, "limits.resumes") {
		t.Errorf("got %+v", a)
	}
	// A person who sets run again starts the count over.
	in.Stopped["ENG-3"] = told("ENG-3")
	if a := find(t, Plan(in), "ENG-3", Continue); a.Attempt != 2 || a.Resumes != 0 {
		t.Errorf("got %+v", a)
	}
	// One whose result was judged does not go on: a person who moves the
	// issue back to where the stage works wants it done again.
	rec := in.Records["ENG-3"]
	rec.Judged = "judged dev 2"
	in.Records["ENG-3"] = rec
	if a := find(t, Plan(in), "ENG-3", Continue); a.Attempt != 3 || a.Resumes != 0 {
		t.Errorf("got %+v", a)
	}
	// Another stage that works in the state is a new attempt, and no
	// resume.
	in = input(t, issue("ENG-4", "in_progress"))
	in.Records["ENG-4"] = Record{V: 1, Stage: "plan", Attempts: map[string]int{"plan": 1, "dev": 1}, Resumes: map[string]int{"dev": 3}}
	if a := find(t, Plan(in), "ENG-4", Continue); a.Stage != "dev" || a.Attempt != 2 || a.Resumes != 0 {
		t.Errorf("got %+v", a)
	}
	// A resume takes room, and waits while the agent is paused or the
	// file is not applied.
	in = input(t, issue("ENG-1", "in_progress"), issue("ENG-2", "inbox"))
	in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
	in.Config.Limits.ActiveIssues = 1
	if got, want := summary(Plan(in)), []string{"resume:ENG-1:dev", "hold:ENG-2:plan"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	c = claim("dev", "in_progress", "r1")
	c.Settings = config.Resolved{Agent: "claude"}
	in.Claims["ENG-1"] = c
	in.Paused["claude"] = "Orca is not running"
	if a := find(t, Plan(in), "ENG-1", Hold); a.Reason != "the agent claude waits: Orca is not running" {
		t.Errorf("got %+v", a)
	}
	in.Paused, in.Stale = nil, []string{"repos.source"}
	if a := find(t, Plan(in), "ENG-1", Hold); !strings.Contains(a.Reason, "repos.source") {
		t.Errorf("got %+v", a)
	}
}

// TestCut resumes a stage that says why its run ended: one that waited for
// its provider does not count, and the last reason is told at the limit.
func TestCut(t *testing.T) {
	in := input(t, issue("ENG-1", "in_progress"))
	c := claim("dev", "in_progress", "r1")
	c.Resumes, c.Cut, c.Free = 3, "Orca is not running", true
	in.Claims["ENG-1"] = c
	in.Runs["r1"] = RunDead
	if a := find(t, Plan(in), "ENG-1", Resume); a.Resumes != 3 || a.Worker != "ctx_1" || a.Reason != "Orca is not running" {
		t.Errorf("got %+v", a)
	}
	c.Cut, c.Free = "the worker exited without a report", false
	in.Claims["ENG-1"] = c
	if a := find(t, Plan(in), "ENG-1", Stop); !strings.HasSuffix(a.Reason, "after 3 resumes, which is limits.resumes: the worker exited without a report") {
		t.Errorf("got %+v", a)
	}
}

// TestWaitingWorker goes on with the worker that waits for an answer when
// its stage goes on, and lets it go when another thing comes.
func TestWaitingWorker(t *testing.T) {
	m := told("ENG-1")
	m.Stage, m.Worker = "dev", "ctx_9"
	in := input(t, issue("ENG-1", "in_progress"))
	in.Stopped["ENG-1"] = m
	in.Records["ENG-1"] = Record{V: 1, Stage: "dev", Attempts: map[string]int{"dev": 1}}
	acts := Plan(in)
	if re, a := find(t, acts, "ENG-1", Reinstall), find(t, acts, "ENG-1", Continue); re.Worker != "" || a.Worker != "ctx_9" || a.Attempt != 1 {
		t.Errorf("got %+v, %+v", re, a)
	}
	w := WritesOf(in, nil, acts)
	if w.Start["eng-1"].Claim.Worker != "ctx_9" || w.Reinstall["eng-1"].Worker != "" {
		t.Errorf("got %+v", w)
	}
	for _, state := range []string{"todo", "ready_to_dev"} {
		in.Issues[0].State = state
		acts := Plan(in)
		if re := find(t, acts, "ENG-1", Reinstall); re.Worker != "ctx_9" {
			t.Errorf("%s: got %+v", state, re)
		}
		if w := WritesOf(in, nil, acts); w.Reinstall["eng-1"].Worker != "ctx_9" || w.Start["eng-1"].Claim.Worker != "" {
			t.Errorf("%s: got %+v", state, w)
		}
	}
}

// TestUnreadable leaves an issue alone whose kv this build does not read,
// and counts it as a stage that runs.
func TestUnreadable(t *testing.T) {
	in := input(t, issue("ENG-1", "in_progress"), issue("ENG-2", "inbox"))
	in.Unreadable["ENG-1"] = "kv claim-eng-1: version 2, which a later opstruss-flow wrote"
	in.Folders["ENG-1"] = true
	in.Config.Limits.ActiveIssues = 1
	if got, want := summary(Plan(in)), []string{"hold:ENG-1", "hold:ENG-2:plan"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestKeptWorker keeps the worker of an issue that stopped: it may wait
// for the answer of a person.
func TestKeptWorker(t *testing.T) {
	is := issue("ENG-1", "in_progress")
	is.Flow = FlowStopped
	in := input(t, is)
	in.Claims["ENG-1"] = claim("dev", "in_progress", "r1")
	if a := find(t, Plan(in), "ENG-1", Release); a.Worker != "ctx_1" {
		t.Errorf("got %+v", a)
	}
	in.Stopped["ENG-1"] = told("ENG-1")
	if a := find(t, Plan(in), "ENG-1", Release); a.Worker != "" {
		t.Errorf("got %+v", a)
	}
	// So does one that a person set run on again, whose claim is still
	// there: the next tick starts its counts over.
	in.Issues[0].Flow = FlowRun
	if got, want := summary(Plan(in)), []string{"release:ENG-1:dev"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// A stop that was cut off goes on, also after the label changed, but
	// not while the run of the stage lives, which may be at it.
	in.Stopped["ENG-1"] = Stopped{V: 1, Issue: "ENG-1", Stage: "dev", Reason: "no"}
	for _, flow := range []string{FlowRun, FlowStopped, FlowOff} {
		in.Issues[0].Flow = flow
		if a := find(t, Plan(in), "ENG-1", Stop); a.Reason != "no" || a.Stage != "dev" || a.Worker != "" {
			t.Errorf("%s: got %+v", flow, a)
		}
	}
	in.Runs["r1"] = RunAlive
	if got, want := summary(Plan(in)), []string{"leave:ENG-1:dev"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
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
	// The oldest comes first otherwise.
	got = summary(Plan(input(t, issue("ENG-10", "inbox"), issue("ENG-9", "inbox"))))
	if want := []string{"claim:ENG-9:plan", "claim:ENG-10:plan"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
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
	// What a type requires is for the stages that require something.
	in = input(t, issue("ENG-2", "inbox"))
	in.Documents = func(string) map[string]bool { return nil }
	in.Config.Types["chore"].Requires = &[]string{"spec"}
	in.Issues[0].Type = "chore"
	find(t, Plan(in), "ENG-2", NewClaim)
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
	both := issue("ENG-1", "inbox")
	both.Type, both.Unclear = "bug", "the issue has the types bug and docs, and takes one"
	if a := find(t, Plan(input(t, both)), "ENG-1", Stop); a.Reason != both.Unclear {
		t.Errorf("got %+v", a)
	}
	// What takes no room does not wait for it.
	in.Config.Limits.ActiveIssues = 1
	in.Claims["ENG-9"] = claim("dev", "in_progress", "r9")
	in.Issues = append(in.Issues, issue("ENG-9", "in_progress"), issue("ENG-8", "inbox"))
	in.Runs["r9"] = RunAlive
	if got, want := summary(Plan(in)), []string{"leave:ENG-9:dev", "stop:ENG-1:plan", "stop:ENG-2:plan", "hold:ENG-8:plan"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	in = input(t, issue("ENG-3", "ready_to_dev"))
	in.Config.Stages[2].Gate = &config.Gate{Role: "planner", Workflow: "triage"}
	if a := find(t, Plan(in), "ENG-3", Stop); !strings.Contains(a.Reason, "gate") {
		t.Errorf("got %+v", a)
	}
}

func TestHold(t *testing.T) {
	in := input(t, issue("ENG-1", "inbox"))
	in.Paused["claude"] = "Orca is not running"
	if a := find(t, Plan(in), "ENG-1", Hold); a.Reason != "the agent claude waits: Orca is not running" {
		t.Errorf("got %+v", a)
	}
	in = input(t, issue("ENG-1", "inbox"))
	in.Stale = []string{"repos.source"}
	if a := find(t, Plan(in), "ENG-1", Hold); !strings.Contains(a.Reason, "opstruss up -d") {
		t.Errorf("got %+v", a)
	}
}
