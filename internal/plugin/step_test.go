package plugin

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/template"
)

// steps is a stage whose folder is ready, with the skills of spec-kit.
type steps struct {
	*tick
	claim core.Claim
	in    map[string]any
	dir   string
}

func newSteps(t *testing.T, stage, state, role string) *steps {
	t.Helper()
	k, cl := newStage(t)
	k.worktrees()
	for _, name := range []string{"specify", "plan", "tasks", "implement"} {
		file := filepath.Join(k.root, ".claude", "skills", "speckit-"+name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cl.Stage, cl.State = stage, state
	s := &steps{tick: k, claim: cl, dir: k.dirs().RoleDir("ENG-1", role)}
	s.in = map[string]any{"issue": "ENG-1", "claim": cl, "steps": map[string]any{}}
	for _, r := range k.cfg.Repos {
		r.Setup = nil
	}
	s.config()
	// The outputs of the unit, which dispatch gets.
	delete(k.in, "skill")
	s.ok("folder", map[string]any{"stage": stage}, nil)
	return s
}

// config gives the tasks the config as it is now.
func (s *steps) config() {
	s.t.Helper()
	b, err := json.Marshal(s.cfg)
	if err != nil {
		s.t.Fatal(err)
	}
	var cfg any
	if err := json.Unmarshal(b, &cfg); err != nil {
		s.t.Fatal(err)
	}
	s.tick.in["config"] = cfg
}

func (s *steps) run(name string, extra map[string]any, out any) (string, int) {
	s.t.Helper()
	in := map[string]any{}
	for k, v := range s.in {
		in[k] = v
	}
	for k, v := range extra {
		in[k] = v
	}
	return s.task(name, in, out)
}

func (s *steps) ok(name string, extra map[string]any, out any) string {
	s.t.Helper()
	log, code := s.run(name, extra, out)
	if code != 0 {
		s.t.Fatalf("%s: exit %d: %s", name, code, log)
	}
	return log
}

func (s *steps) write(name, text string) {
	s.t.Helper()
	file := filepath.Join(s.dir, "specs", "ENG-1", name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// stepOut are the outputs of step, as the component reads them.
type stepOut struct {
	Run           bool              `json:"run"`
	Key           string            `json:"key"`
	Step          core.Step         `json:"step"`
	Before        jsontext.Value    `json:"before"`
	Session       core.Session      `json:"session"`
	SessionBefore jsontext.Value    `json:"session_before"`
	Start         startInput        `json:"start"`
	Facts         map[string]string `json:"facts"`
}

func TestCoreBuiltin(t *testing.T) {
	s := newSteps(t, "plan", "planning", "planner")
	var w core.Workflow
	log := s.ok("builtin", map[string]any{"stage": "plan"}, &w)
	if len(w.Steps) != 3 || w.Steps[0].Skill != "speckit-specify" || w.Check || !strings.Contains(log, "step specify: speckit-specify\n") {
		t.Errorf("got %+v: %s", w, log)
	}
	// Each text that a built-in workflow names is there.
	for _, st := range s.cfg.Stages {
		for _, docs := range []map[string]bool{{"plan": true, "tasks": true}, {}} {
			for _, planned := range []bool{false, true} {
				for _, base := range []string{"feature", "bug"} {
					w, err := core.BuiltIn(core.WorkflowInput{Config: s.cfg, Stage: st, Base: base, Planned: planned, Documents: docs, Prompts: func(string) bool { return false }})
					if err != nil {
						continue
					}
					for _, step := range w.Steps {
						if _, err := (stepInput{Skill: step.Skill, Prompt: step.Prompt}).text(t.TempDir()); err != nil {
							t.Error(err)
						}
						if text, _ := template.Prompt(t.TempDir(), step.Skill+step.Prompt); text == "" {
							t.Errorf("%s: nothing goes with %s", st.Name, step.Skill+step.Prompt)
						}
					}
				}
			}
		}
	}
	// The template of a workspace names one.
	if _, err := template.Prompt(t.TempDir(), "chore"); err != nil {
		t.Error(err)
	}
}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestCoreStep(t *testing.T) {
	s := newSteps(t, "plan", "planning", "planner")
	specify := map[string]any{"id": "specify", "skill": "speckit-specify", "files": []string{"spec.md"}, "result": false}
	var out stepOut
	s.ok("step", specify, &out)
	w := out.Step.Last()
	if !out.Run || out.Key != "step-eng-1-plan-1-specify" || out.Step.Status != core.StepRunning || out.Step.Run != stageRun || len(out.Step.Work) != 1 ||
		!uuid.MatchString(w.Request) || time.Since(w.Started) > time.Minute || string(out.Before) != "null" {
		t.Errorf("got %+v", out)
	}
	if out.Session.Issue != "ENG-1" || !uuid.MatchString(out.Session.Request) || out.Session.Request == w.Request || out.Session.Run != "" || string(out.SessionBefore) != "null" {
		t.Errorf("session %+v", out.Session)
	}
	if st := out.Start; st.Title != "ENG-1 plan: specify" || st.Folder != s.dir || st.Request != w.Request || st.FollowUp != nil || !st.Since.Equal(w.Started) {
		t.Errorf("start %+v", st)
	}
	b, err := os.ReadFile(out.Start.Prompt)
	if err != nil || !strings.Contains(string(b), "Run the skill `speckit-specify`") || !strings.Contains(string(b), "The feature is the issue") {
		t.Errorf("prompt %s, %v", b, err)
	}
	if out.Facts["state"] != "running" || out.Facts["step"] != "specify" || out.Facts["stage"] != "plan" || out.Facts["agent"] != "claude opus high" {
		t.Errorf("facts %v", out.Facts)
	}
	agents, err := os.ReadFile(filepath.Join(s.dir, "AGENTS.md"))
	if err != nil || !strings.Contains(string(agents), "on `main`") {
		t.Errorf("%s, %v", agents, err)
	}

	kv := func(status core.StepStatus, run string, w core.StepWork) map[string]any {
		return map[string]any{"step-eng-1-plan-1-specify": core.Step{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: 1, ID: "specify", Status: status, Run: run, Work: []core.StepWork{w}}}
	}
	with := func(m map[string]any, kv map[string]any) map[string]any {
		out := map[string]any{"steps": kv}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	// A worker that may run: its folder stays as it is, and its start is
	// the one that kv holds.
	if err := os.WriteFile(filepath.Join(s.dir, "AGENTS.md"), []byte("as it was"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.write("result.json", `{"verdict":"pass"}`)
	old := core.StepWork{Request: "q1", Worker: "ctx_1", Started: time.Now().Add(-time.Hour).UTC(), Status: core.StepRunning}
	out = stepOut{}
	log := s.ok("step", with(specify, kv(core.StepRunning, "killed", old)), &out)
	if !out.Run || out.Start.Request != "q1" || !out.Start.Since.Equal(old.Started) || len(out.Step.Work) != 1 || out.Step.Run != stageRun || !strings.Contains(string(out.Before), "killed") ||
		!strings.Contains(log, "goes on with the worker of its request") {
		t.Errorf("got %+v: %s", out, log)
	}
	if b, _ := os.ReadFile(filepath.Join(s.dir, "AGENTS.md")); string(b) != "as it was" {
		t.Errorf("AGENTS.md %s", b)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "specs", "ENG-1", "result.json")); err != nil {
		t.Error(err)
	}
	// One that asked goes on with the answer.
	s.write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	s.write("answers.md", "Blue.\n")
	old.Status, old.Reason, old.Ended = core.StepAsked, "Which?", time.Now().Add(-time.Minute).UTC()
	s.in["record"] = core.Record{V: 1, Issue: "ENG-1", Granted: time.Now().UTC()}
	out = stepOut{}
	s.ok("step", with(specify, kv(core.StepAsked, "r1", old)), &out)
	if f := out.Start.FollowUp; f == nil || f.Worker != "ctx_1" || f.Subject != "Go on with ENG-1 plan: specify" || !strings.Contains(f.Body, "A person answered you: `specs/ENG-1/answers.md`") ||
		strings.Contains(f.Body, "result.json") || len(out.Step.Work) != 2 || out.Step.Last().Follow != "ctx_1" || !strings.HasSuffix(out.Start.Prompt, "plan-1-specify-2.md") {
		t.Errorf("got %+v, %+v", out.Start, f)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "specs", "ENG-1", "result.json")); err == nil {
		t.Error("the question is still the result")
	}
	if b, _ := os.ReadFile(filepath.Join(s.dir, "specs", "ENG-1", "earlier.md")); !strings.Contains(string(b), "Which?") {
		t.Errorf("earlier.md %s", b)
	}
	// Nothing to do.
	delete(s.in, "record")
	s.write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	for want, in := range map[string]map[string]any{
		"it is done": with(specify, kv(core.StepDone, "r1", old)),
		"the stage ended with the verdict needs_input": {"id": "plan", "skill": "speckit-plan"},
		"it waits for an answer":                       with(specify, kv(core.StepAsked, stageRun, old)),
	} {
		var out stepOut
		if log := s.ok("step", in, &out); out.Run || !strings.Contains(log, "has nothing to do: "+want) {
			t.Errorf("got %+v: %s", out, log)
		}
	}
	// A workflow that is not right, and a limit that is reached.
	fails := func(want string, in map[string]any) {
		t.Helper()
		if log, code := s.run("step", in, nil); code != 1 || !strings.Contains(log, want) {
			t.Errorf("exit %d: %s; want %s", code, log, want)
		}
	}
	if err := os.Remove(filepath.Join(s.dir, "specs", "ENG-1", "result.json")); err != nil {
		t.Fatal(err)
	}
	fails("is done in this run already", with(specify, kv(core.StepDone, stageRun, old)))
	// A person did not act in the runner, so the issue stops again.
	fails("Which?", with(specify, kv(core.StepWaiting, "r1", old)))
	if e, ok := (stageTask{dirs: s.dirs(), issue: "ENG-1", run: stageRun}).ending(); !ok || e.Kind != core.EndWaiting || e.Reason != "the step specify: Which?" {
		t.Errorf("ending %+v", e)
	}
	fails(`"1" is not an id of a step`, map[string]any{"id": "1", "prompt": "bug"})
	fails("needs a skill or a prompt, and not both", map[string]any{"id": "a"})
	fails("needs a skill or a prompt, and not both", map[string]any{"id": "a", "prompt": "bug", "skill": "speckit-plan"})
	fails("has the role reviewer, and this version", map[string]any{"id": "a", "prompt": "bug", "role": "reviewer"})
	fails(`"../x" is not a file in specs/ENG-1/`, map[string]any{"id": "a", "prompt": "bug", "files": []string{"../x"}})
	fails("no prompt none: write prompts/none.md", map[string]any{"id": "a", "prompt": "none"})
	fails("the workspace has no skill speckit-none", map[string]any{"id": "a", "skill": "speckit-none"})
	fails("kv step-eng-1-plan-1-specify: version 2", with(specify, map[string]any{"step-eng-1-plan-1-specify": map[string]any{"v": 2, "issue": "ENG-1"}}))
	old.Usage = runner.Usage{"opus": {Input: 5_000_000}}
	fails("the stage plan used 5M tokens, and limits.stage_tokens is 5M", map[string]any{"id": "a", "prompt": "bug", "steps": kv(core.StepDone, "r1", old)})
	// Which a worker that runs already may go on over.
	out = stepOut{}
	s.ok("step", with(specify, kv(core.StepRunning, "r1", old)), &out)
	if !out.Run || out.Facts["tokens"] != "plan 5M" {
		t.Errorf("got %+v", out)
	}
	// The step failed, and finish says why.
	if e, ok := (stageTask{dirs: s.dirs(), issue: "ENG-1", run: stageRun}).ending(); !ok || e.Task != "" || !strings.HasPrefix(e.Reason, "the step a: the stage plan used 5M tokens") {
		t.Errorf("ending %+v", e)
	}
	// Another run of the issue has no business in the folder.
	other := s.claim
	other.Run = "other"
	fails(`the claim of ENG-1 is of the run "other"`, map[string]any{"id": "a", "prompt": "bug", "claim": other})
}

func TestCoreStepEnd(t *testing.T) {
	s := newSteps(t, "plan", "planning", "planner")
	tasks := map[string]any{"id": "tasks", "skill": "speckit-tasks", "files": []string{"tasks.md"}}
	var begun stepOut
	s.ok("step", tasks, &begun)
	end := func(extra map[string]any) (out stepEnded, log string) {
		t.Helper()
		in := map[string]any{"step": begun.Step, "worker": "ctx_1", "status": "done", "summary": "Reported.", "usage": map[string]any{"opus": map[string]any{"input": 10, "output": 20}}}
		for k, v := range tasks {
			in[k] = v
		}
		for k, v := range extra {
			in[k] = v
		}
		log = s.ok("step-end", in, &out)
		return out, log
	}
	ending := func() ending {
		t.Helper()
		e, _ := (stageTask{dirs: s.dirs(), issue: "ENG-1", run: stageRun}).ending()
		if err := os.Remove(endingFile(s.dirs(), "ENG-1")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return e
	}
	if out, log := end(nil); out.Reason != "it left no specs/ENG-1/tasks.md, result.json" || out.Release != "ctx_1" || out.Worker != "" || out.Step.Status != core.StepFailed || !strings.Contains(log, "the step tasks ended: it left no") {
		t.Errorf("got %+v: %s", out, log)
	}
	if e := ending(); e.Task != "the step tasks" || !strings.Contains(e.Reason, "tasks.md") || e.Kind != "" {
		t.Errorf("ending %+v", e)
	}
	s.write("tasks.md", "- [ ] T001 a\n- [X] T002 b\n")
	s.write("result.json", `{"verdict":"pass","sumary":"x"}`)
	if out, _ := end(nil); out.Reason != "result.json: unknown key sumary" {
		t.Errorf("got %+v", out)
	}
	ending()
	s.write("result.json", `{"verdict":"pass","summary":"x","scope":["source"],"issue_type":"bug"}`)
	out, _ := end(map[string]any{"denied": []string{"Bash: mkdir /x"}})
	w := out.Step.Last()
	if out.Reason != "" || out.Release != "ctx_1" || out.Worker != "" || out.Step.Status != core.StepDone || w.Usage["opus"].Output != 20 || w.LeftAfter != 1 || w.LeftBefore != 0 ||
		!slices.Equal(w.Denied, []string{"Bash: mkdir /x"}) || len(out.Step.Heads) != 2 || out.Cut != "" || out.Free || out.Pause != "" || out.Facts != nil {
		t.Errorf("got %+v", out)
	}
	if e := ending(); e.Reason != "" {
		t.Errorf("ending %+v", e)
	}
	// A question keeps the worker, and the run goes on to its end.
	s.write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	if out, _ := end(nil); out.Reason != "" || out.Release != "" || out.Worker != "ctx_1" || out.Step.Status != core.StepAsked || out.Step.Last().Reason != "Which?" {
		t.Errorf("got %+v", out)
	}
	// What goes on by itself.
	for status, want := range map[string]stepEnded{
		"interrupted":  {Reason: "Reported.", Release: "ctx_1", Cut: "Reported."},
		"rate_limited": {Reason: "the provider of the agent asked to wait: Reported.", Worker: "ctx_1", Cut: "the provider of the agent asked to wait: Reported.", Free: true, Agent: "claude", Pause: "15m0s"},
		"waiting":      {Reason: "Reported.", Worker: "ctx_1"},
		"failed":       {Reason: "the agent could not finish: Reported.", Release: "ctx_1"},
	} {
		s.write("result.json", `{"verdict":"pass","summary":"x"}`)
		out, _ := end(map[string]any{"status": status})
		if out.Reason != want.Reason || out.Release != want.Release || out.Worker != want.Worker || out.Cut != want.Cut || out.Free != want.Free || out.Agent != want.Agent || out.Pause != want.Pause ||
			(out.Facts != nil) != (want.Pause != "") {
			t.Errorf("%s: got %+v", status, out)
		}
		if e := ending(); e.Reason != want.Reason || (e.Kind == "") != (status == "failed") {
			t.Errorf("%s: ending %+v", status, e)
		}
	}
	reset := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if out, _ := end(map[string]any{"status": "rate_limited", "reset_at": reset}); !strings.HasPrefix(out.Pause, "1h0m") && !strings.HasPrefix(out.Pause, "59m") ||
		!strings.Contains(out.Facts["state"], "waits until ") {
		t.Errorf("got %+v", out)
	}
	ending()
	// Cancelled: the worker that started is let go, and finish decides.
	if out, _ := end(map[string]any{"status": ""}); out.Reason != "it was cut off before its worker reported" || out.Release != "ctx_1" || out.Step.Status != core.StepCut || out.Cut != "" {
		t.Errorf("got %+v", out)
	}
	if e := ending(); e.Reason != "" {
		t.Errorf("ending %+v", e)
	}
	// The runner was not reached: the worker of the claim stays, and the
	// step, which may run on.
	if err := writeEnding(s.dirs(), "ENG-1", unreached("wait", "Orca is not running")); err != nil {
		t.Fatal(err)
	}
	cl := s.claim
	cl.Worker = "ctx_0"
	if out, _ := end(map[string]any{"status": "", "worker": "", "claim": cl}); out.Reason != "Orca is not running" || out.Worker != "ctx_0" || out.Release != "" || out.Step.Status != core.StepRunning ||
		!out.Free || out.Pause != "1m0s" || out.Agent != "claude" {
		t.Errorf("got %+v", out)
	}
	// What its role may not change comes before what it says.
	if err := os.WriteFile(filepath.Join(s.dirs().RepoDir("ENG-1", "source"), "go.sum"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	if out, _ := end(nil); !strings.Contains(out.Reason, "the role planner changed what it may not: in source: M go.sum") || out.Release != "ctx_1" {
		t.Errorf("got %+v", out)
	}
	if log, code := s.run("step-end", map[string]any{"id": "other", "skill": "speckit-plan", "step": begun.Step}, nil); code != 1 || !strings.Contains(log, "kv holds no work on the step other") {
		t.Errorf("exit %d: %s", code, log)
	}
}

// unreached is the ending of a task of the runner that did not reach it.
func unreached(task, reason string) ending {
	return ending{Run: stageRun, Task: task, Reason: reason, Kind: core.EndPaused}
}

func TestCoreCheck(t *testing.T) {
	s := newSteps(t, "dev", "in_progress", "developer")
	ran := filepath.Join(t.TempDir(), "ran")
	checks := func(script string) {
		for _, r := range s.cfg.Repos {
			r.Setup, r.Check = []string{"sh", "-c", "echo setup >> " + ran}, []string{"sh", "-c", script}
		}
		s.config()
	}
	type result struct {
		Reason string         `json:"reason"`
		Key    string         `json:"key"`
		Step   core.Step      `json:"step"`
		Before jsontext.Value `json:"before"`
	}
	checks("basename $PWD >> " + ran + "; echo slot $OPSTRUSS_FLOW_SLOT")
	var out result
	if log := s.ok("check", nil, &out); out.Reason != "" || !strings.Contains(log, "no repository with a check changed") {
		t.Errorf("got %+v: %s", out, log)
	}
	if err := os.WriteFile(filepath.Join(s.dirs().RepoDir("ENG-1", "source"), "new.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	log := s.ok("check", nil, &out)
	if b, _ := os.ReadFile(ran); out.Reason != "" || out.Key != "" || string(b) != "setup\nsource\n" || !strings.Contains(log, "slot 1\n") {
		t.Errorf("got %+v, ran %q: %s", out, b, log)
	}
	// One that fails makes the last step that was done go on.
	checks("echo broken >&2; exit 3")
	step := func(id string, ended time.Duration) core.Step {
		return core.Step{V: 1, Issue: "ENG-1", Stage: "dev", Attempt: 1, ID: id, Status: core.StepDone, Run: "r0",
			Work: []core.StepWork{{Request: "q", Ended: time.Now().Add(ended).UTC(), Status: core.StepDone}}}
	}
	kv := map[string]any{"step-eng-1-dev-1-implement": step("implement", -time.Hour), "step-eng-1-dev-1-converge": step("converge", -time.Minute)}
	s.ok("check", map[string]any{"steps": kv}, &out)
	if !strings.Contains(out.Reason, "check of source: sh -c") || !strings.Contains(out.Reason, "exit status 3: broken") || out.Key != "step-eng-1-dev-1-converge" ||
		out.Step.Status != core.StepFailed || !strings.Contains(out.Step.Last().Reason, "The checks of its work failed: check of source") || !strings.Contains(string(out.Before), `"done"`) {
		t.Errorf("got %+v", out)
	}
	if e, ok := (stageTask{dirs: s.dirs(), issue: "ENG-1", run: stageRun}).ending(); !ok || e.Task != "" || e.Reason != out.Reason {
		t.Errorf("ending %+v", e)
	}
	out = result{}
	if s.ok("check", nil, &out); out.Reason == "" || out.Key != "" {
		t.Errorf("without a step: %+v", out)
	}
	// Nothing is checked of a stage that ended before its last step.
	s.write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	out = result{}
	if log := s.ok("check", nil, &out); out.Reason != "" || !strings.Contains(log, "no checks: the stage ended with the verdict needs_input") {
		t.Errorf("got %+v: %s", out, log)
	}
	s.write("result.json", `{"verdict":"pass"}`)
	s.cfg.Repos["source"].Base = ""
	s.config()
	if log, code := s.run("check", nil, nil); code != 1 || !strings.Contains(log, "repos.source has no base") {
		t.Errorf("exit %d: %s", code, log)
	}
	s.cfg.Repos["source"].Check = nil
	s.config()
	if log := s.ok("check", map[string]any{"branches": map[string]string{"source": "main"}}, &out); !strings.Contains(log, "no repository with a check changed") {
		t.Error(log)
	}
}

func TestCoreTasksLeft(t *testing.T) {
	s := newSteps(t, "dev", "in_progress", "developer")
	var out struct {
		Left     int  `json:"left"`
		Progress bool `json:"progress"`
	}
	if s.ok("tasks-left", nil, &out); out.Left != 0 || out.Progress {
		t.Errorf("got %+v", out)
	}
	s.write("tasks.md", "- [ ] T001 a\n- [ ] T002 b\n- [X] T003 c\n")
	kv := map[string]any{"step-eng-1-dev-1-implement": core.Step{V: 1, Issue: "ENG-1", Stage: "dev", Attempt: 1, ID: "implement", Status: core.StepDone,
		Work: []core.StepWork{{LeftBefore: 3, LeftAfter: 2, Status: core.StepDone}}}}
	if s.ok("tasks-left", map[string]any{"steps": kv}, &out); out.Left != 2 || !out.Progress {
		t.Errorf("got %+v", out)
	}
}
