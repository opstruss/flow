package core

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/runner"
)

var planClaim = Claim{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: 2, Run: "r2"}

// granted is the record of an issue that a person just set run on again.
var granted = Record{V: 1, Issue: "ENG-1", Granted: now.Add(-time.Minute)}

func step(id string, status StepStatus, work ...StepWork) Step {
	return Step{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: 2, ID: id, Status: status, Run: "r1", Work: work}
}

// TestPlanStep has one case for each state that a step may be in.
func TestPlanStep(t *testing.T) {
	old := StepWork{Request: "q1", Worker: "ctx_1", Started: now.Add(-time.Hour), Ended: now.Add(-30 * time.Minute), Status: StepRunning, Reason: "a prompt"}
	follow := old
	follow.Follow = "ctx_0"
	later := old
	later.Ended = now
	mine := func(s Step) Step {
		s.Run = "r2"
		return s
	}
	other := step("specify", StepDone, old)
	other.Attempt = 1
	cases := []struct {
		name  string
		steps []Step
		over  string
		want  string
	}{
		{"new", nil, "", "start"},
		{"new, after another attempt", []Step{other}, "", "start"},
		{"new, after the stage ended", nil, Fail, "skip: the stage ended with the verdict fail"},
		{"done", []Step{step("specify", StepDone, old)}, "", "skip: it is done"},
		{"done twice in a run", []Step{mine(step("specify", StepDone, old))}, "", "error: it is done in this run already"},
		{"a daemon that was killed", []Step{step("specify", StepRunning, old)}, "", "attach to q1"},
		{"also of a follow-up", []Step{step("specify", StepRunning, follow)}, "", "attach to q1 of ctx_0"},
		{"a person acted in the runner", []Step{step("specify", StepWaiting, old)}, "", "attach to q1"},
		{"an answer", []Step{step("specify", StepAsked, old)}, NeedsInput, "follow ctx_1"},
		{"no answer yet", []Step{mine(step("specify", StepAsked, later))}, NeedsInput, "skip: it waits for an answer"},
		{"a daemon that was killed before the issue stopped", []Step{step("specify", StepAsked, later)}, NeedsInput, "skip: it waits for an answer"},
		{"no one acted in the runner", []Step{step("specify", StepWaiting, later)}, "", "waits: a prompt"},
		{"a provider that asked to wait", []Step{step("specify", StepPaused, old)}, "", "follow ctx_1"},
		{"a question of a worker that is not known", []Step{step("specify", StepAsked, StepWork{Request: "q1"})}, "", "start"},
		{"cut off", []Step{step("specify", StepCut, old)}, "", "start"},
		{"failed", []Step{step("specify", StepFailed, old)}, Pass, "start"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := fmt.Sprintf("%+v", c.steps)
			p, err := PlanStep(planClaim, granted, c.steps, "specify", c.over, now, func() string { return "q2" })
			got := ""
			switch last := p.Step.Last(); {
			case err != nil:
				got = "error: " + err.Error()
			case p.Skip != "":
				got = "skip: " + p.Skip
			case p.Waits != "":
				got = "waits: " + p.Waits
			case p.Attach:
				got = "attach to " + last.Request
				if last.Follow != "" {
					got += " of " + last.Follow
				}
			case p.Follow() != "":
				got = "follow " + p.Follow()
			default:
				got = "start"
			}
			if !strings.HasPrefix(got, c.want) {
				t.Errorf("got %s, want %s", got, c.want)
			}
			if s := p.Step; p.Skip+p.Waits == "" && err == nil {
				last := s.Last()
				if s.Status != StepRunning || s.Run != "r2" || last.Status != StepRunning || s.Key() != "step-eng-1-plan-2-specify" {
					t.Errorf("got %+v", s)
				}
				if !p.Attach && (last.Request != "q2" || !last.Started.Equal(now) || last.Worker != "" || len(s.Work) != 1+workOf(c.steps)) {
					t.Errorf("got %+v", s)
				}
			}
			if after := fmt.Sprintf("%+v", c.steps); after != before {
				t.Errorf("the steps changed: %s", after)
			}
		})
	}
}

// workOf counts the work on the step specify of attempt 2.
func workOf(steps []Step) (n int) {
	for _, s := range steps {
		if s.Attempt == 2 {
			n += len(s.Work)
		}
	}
	return n
}

func TestEndStep(t *testing.T) {
	at := now.Add(-time.Hour)
	running := step("tasks", StepRunning, StepWork{Request: "q0", Status: StepCut, Usage: runner.Usage{"opus": {Input: 1}}},
		StepWork{Request: "q1", Started: at, Status: StepRunning, LeftBefore: 5})
	usage := runner.Usage{"opus": {Input: 10, Output: 20}}
	cases := []struct {
		name   string
		r      Report
		status StepStatus
		reason string // what the step keeps
		kind   string
		keep   bool
		ends   bool
	}{
		{"done", Report{Status: runner.Done, Result: &Result{Verdict: Pass}}, StepDone, "", "", false, false},
		{"done without a result", Report{Status: runner.Done}, StepDone, "", "", false, false},
		{"a question", Report{Status: runner.Done, Result: &Result{Verdict: NeedsInput, Summary: "Which?"}, Missing: []string{"tasks.md"}}, StepAsked, "Which?", "", true, false},
		{"a question of one that reports a failure", Report{Status: runner.Failed, Result: &Result{Verdict: NeedsInput, Summary: "Which?"}}, StepAsked, "Which?", "", true, false},
		{"a rejection", Report{Status: runner.Done, Result: &Result{Verdict: Fail, Summary: "No test."}, Missing: []string{"x.md"}}, StepDone, "No test.", "", false, false},
		{"a failure", Report{Status: runner.Failed, Summary: "no access", Result: &Result{Verdict: Pass}}, StepFailed, "the agent could not finish: no access", "", false, true},
		{"a wrong result", Report{Status: runner.Done, Wrong: errors.New("result.json: verdict is missing")}, StepFailed, "result.json: verdict is missing", "", false, true},
		{"files that are not there", Report{Status: runner.Done, Missing: []string{"plan.md", "tasks.md"}}, StepFailed, "it left no specs/ENG-1/plan.md, tasks.md", "", false, true},
		{"what its role may not", Report{Status: runner.Done, Broken: errors.New("the role planner changed what it may not"), Result: &Result{Verdict: NeedsInput}}, StepFailed, "the role planner changed", "", false, true},
		{"interrupted", Report{Status: runner.Interrupted, Summary: "the worker exited"}, StepCut, "the worker exited", EndCut, false, true},
		{"waiting", Report{Status: runner.Waiting, Summary: "the worker waits"}, StepWaiting, "the worker waits", EndWaiting, true, true},
		{"rate limited", Report{Status: runner.RateLimited, Summary: "5h limit"}, StepPaused, "asked to wait: 5h limit", EndPaused, true, true},
		{"cancelled", Report{}, StepCut, "it was cut off before its worker reported", "", false, true},
		{"interrupted without a word", Report{Status: runner.Interrupted}, StepCut, "", EndCut, false, true},
		{"a status of a later runner", Report{Status: "bored"}, StepFailed, "the status bored", "", false, true},
	}
	for _, c := range cases {
		c.r.Worker, c.r.Usage, c.r.Now, c.r.Left, c.r.Heads = "ctx_2", usage, now, 2, map[string]string{"app": "abc"}
		e := EndStep(running, c.r)
		w := e.Step.Last()
		if e.Step.Status != c.status || w.Status != c.status || !strings.Contains(w.Reason, c.reason) || c.reason == "" && w.Reason != "" ||
			e.Kind != c.kind || e.Keep != c.keep || (e.Reason != "") != c.ends {
			t.Errorf("%s: got %+v", c.name, e)
		}
		if w.Worker != "ctx_2" || !w.Ended.Equal(now) || w.Usage["opus"].Output != 20 || w.LeftBefore != 5 || w.LeftAfter != 2 || len(e.Step.Work) != 2 ||
			(e.Step.Heads != nil) != (c.status == StepDone && c.reason == "") {
			t.Errorf("%s: got %+v", c.name, e.Step)
		}
	}
	if running.Status != StepRunning || running.Last().Worker != "" {
		t.Errorf("the step changed: %+v", running)
	}
	// Until when the provider asks to wait, within bounds.
	for reset, want := range map[time.Duration]time.Duration{0: pauseDefault, 90 * time.Minute: 90 * time.Minute, -time.Hour: time.Minute, 1000 * time.Hour: pauseMost} {
		r := Report{Status: runner.RateLimited, Now: now}
		if reset != 0 {
			r.ResetAt = now.Add(reset)
		}
		if e := EndStep(running, r); e.Pause != want {
			t.Errorf("%s: %s", reset, e.Pause)
		}
	}
	// A runner that is not reached says nothing of the worker.
	e := EndStep(running, Report{Unreachable: "Orca is not running", Now: now})
	if e.Step.Status != StepRunning || !e.Step.Last().Ended.IsZero() || e.Kind != EndPaused || !e.Keep || e.Pause != pauseUnreachable || e.Reason != "Orca is not running" {
		t.Errorf("got %+v", e)
	}
	// What kv keeps of a reason is bounded, and of the refused prompts.
	long := Report{Status: runner.Failed, Summary: strings.Repeat("é", 3000), Denied: make([]string, 50)}
	long.Denied[0] = strings.Repeat("é", 300)
	if e := EndStep(running, long); len([]rune(e.Reason)) > reasonMost+2 || len(e.Step.Last().Denied) != deniedMost || len([]rune(e.Step.Last().Denied[0])) > 202 {
		t.Errorf("%d runes, denied %q", len([]rune(e.Reason)), e.Step.Last().Denied)
	}
}

func TestReopen(t *testing.T) {
	done := func(id string, ended time.Duration, before, after int) Step {
		return step(id, StepDone, StepWork{Request: "q", Started: now, Ended: now.Add(ended), Status: StepDone, LeftBefore: before, LeftAfter: after})
	}
	later := done("other", time.Hour, 9, 1)
	later.Attempt = 3
	steps := []Step{done("implement", time.Minute, 5, 3), done("converge-1", 2*time.Minute, 3, 3), later, step("check", StepFailed)}
	if Working(planClaim, steps) != "" || Working(planClaim, append(steps, step("x", StepWaiting))) != "x" || Working(planClaim, []Step{step("y", StepRunning)}) != "y" {
		t.Error("working")
	}
	if Progress(planClaim, steps) || !Progress(planClaim, steps[:1]) || Progress(planClaim, nil) {
		t.Error("progress")
	}
	s, ok := Reopen(planClaim, steps, "check of app failed")
	if !ok || s.ID != "converge-1" || s.Status != StepFailed || s.Last().Reason != "check of app failed" || steps[1].Status != StepDone {
		t.Errorf("got %+v", s)
	}
	if _, ok := Reopen(planClaim, steps[3:], "x"); ok {
		t.Error("no step was done")
	}
}

func TestTasksLeft(t *testing.T) {
	for text, want := range map[string]int{
		"": 0,
		"# Tasks\n\n- [ ] T001 a\n- [X] T002 b\n- [x] T003 c\n  - [ ] T004 d\n* [ ] e\n- [] f\n-[ ] g\ntext - [ ] h\n": 3,
	} {
		if got := TasksLeft([]byte(text)); got != want {
			t.Errorf("%q: %d, want %d", text, got, want)
		}
	}
}

func TestLimit(t *testing.T) {
	cfg := fullConfig(t, func(c *config.Config) { c.Limits.IssueTokens, c.Limits.StageTokens = 10_000, 4_000 })
	use := func(stage string, attempt int, at time.Time, input int64) Step {
		return Step{V: 1, Issue: "ENG-1", Stage: stage, Attempt: attempt, ID: "x", Work: []StepWork{{Started: at,
			Usage: runner.Usage{"opus": {Input: 100, CacheWrite: input - 200, Output: 100, CacheRead: 1_000_000}}}}}
	}
	old, rec := now.Add(-time.Hour), Record{V: 1, Issue: "ENG-1", Granted: now.Add(-time.Minute)}
	steps := []Step{use("plan", 1, now, 3_000), use("plan", 2, now, 3_999), use("dev", 1, old, 50_000)}
	if got := Limit(cfg, planClaim, rec, steps); got != "" {
		t.Errorf("got %s", got)
	}
	steps = append(steps, use("plan", 2, now, 1_200))
	if got := Limit(cfg, planClaim, rec, steps); got != "the stage plan used 5.2k tokens, and limits.stage_tokens is 4k" {
		t.Errorf("got %s", got)
	}
	cfg.Limits.StageTokens = 0
	if got := Limit(cfg, planClaim, rec, steps); got != "" {
		t.Errorf("got %s", got)
	}
	steps = append(steps, use("review", 1, now, 2_000))
	if got := Limit(cfg, planClaim, rec, steps); got != "the issue used 10.2k tokens, and limits.issue_tokens is 10k" {
		t.Errorf("got %s", got)
	}
	// What it used before a person set run on it again does not count.
	rec.Granted = now.Add(time.Minute)
	if got := Limit(cfg, planClaim, rec, steps); got != "" {
		t.Errorf("got %s", got)
	}
	// But the status says all that it used.
	if got := TokensText(cfg, steps); got != "plan 8.2k, dev 50k, review 2k; 60.2k in all, and 5M read from caches" {
		t.Errorf("got %s", got)
	}
	if got := TokensText(cfg, steps[2:3]); got != "dev 50k, and 1M read from caches" {
		t.Errorf("got %s", got)
	}
	if got := TokensText(cfg, []Step{{Work: []StepWork{{}}}}); got != "" {
		t.Errorf("got %s", got)
	}
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1k", 1250: "1.2k", 12_345: "12.3k", 999_949: "999.9k", 999_950: "1M", 2_400_000: "2.4M", 1_500_000_000: "1500M"} {
		if got := tokens(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}

func TestReadSteps(t *testing.T) {
	s := step("specify", StepDone)
	got, err := ReadSteps(map[string]jsontext.Value{"step-eng-1-plan-2-specify": raw(t, s)}, "ENG-1")
	if err != nil || len(got) != 1 || got[0].ID != "specify" {
		t.Errorf("got %+v, %v", got, err)
	}
	for key, v := range map[string]string{
		"step-eng-1-plan-2-tasks":   string(raw(t, s)),
		"step-eng-1-plan-2-specify": `{"v":2,"issue":"ENG-1"}`,
		"step-eng-1-plan-1-specify": `{"v":1,"issue":"ENG-2"}`,
	} {
		if _, err := ReadSteps(map[string]jsontext.Value{key: jsontext.Value(v)}, "ENG-1"); err == nil || !strings.Contains(err.Error(), "kv "+key) {
			t.Errorf("%s: %v", key, err)
		}
	}
	for id, want := range map[string]bool{"specify": true, "converge-1": true, "a_b": true, "": false, "1": false, "A": false, "a/b": false, strings.Repeat("a", 51): false} {
		if IsStepID(id) != want {
			t.Errorf("%q", id)
		}
	}
}

func TestReadSession(t *testing.T) {
	request := func() string { return "q1" }
	for _, v := range []string{"", "null"} {
		if s, err := ReadSession(jsontext.Value(v), "ENG-1", request); err != nil || s != (Session{V: 1, Issue: "ENG-1", Request: "q1"}) {
			t.Errorf("got %+v, %v", s, err)
		}
	}
	s, err := ReadSession(raw(t, Session{V: 1, Issue: "ENG-1", Request: "q0", Run: "run_1"}), "ENG-1", request)
	if err != nil || s.Request != "q0" || s.Run != "run_1" {
		t.Errorf("got %+v, %v", s, err)
	}
	if _, err := ReadSession(jsontext.Value(`{"v":1,"issue":"ENG-2"}`), "ENG-1", request); err == nil || !strings.Contains(err.Error(), "kv runner-eng-1") {
		t.Errorf("got %v", err)
	}
}
