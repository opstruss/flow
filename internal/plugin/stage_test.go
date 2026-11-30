package plugin

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
	"github.com/opstruss/flow/internal/workspace"
)

const stageRun = "20261130T100000Z-aaaa"

// newStage is a tick whose claim of ENG-1 is of the run of the task, with
// the worktrees of the issue.
func newStage(t *testing.T) (*tick, core.Claim) {
	t.Helper()
	k := newTick(t)
	t.Setenv("OPSTRUSS_RUN", stageRun)
	k.linear.Edit(func(d *lineartest.Data) {
		is := d.Add("ENG-1", "planning", "flow:run")
		is.Title, is.Body = "Empty config panics", "Run it with no file."
	})
	return k, core.Claim{V: 1, Issue: "ENG-1", Stage: "plan", Workflow: "builtin", Attempt: 1, Run: stageRun, State: "planning", Started: time.Now().UTC(),
		Settings: config.Resolved{Agent: "claude", Kind: "claude", Model: "opus", Effort: "high"}}
}

func (k *tick) dirs() workspace.Dirs { return workspace.Dirs{Root: k.root, Work: k.work} }

// worktrees makes the clones and the worktrees of ENG-1, from repositories
// of this machine.
func (k *tick) worktrees() {
	k.t.Helper()
	ctx := context.Background()
	for name := range k.cfg.Repos {
		dir := k.t.TempDir()
		remote, person := filepath.Join(dir, "remote.git"), filepath.Join(dir, "person")
		must := func(at string, args ...string) {
			k.t.Helper()
			if _, err := (git.Git{Dir: at}).Run(ctx, append([]string{"-c", "user.name=A", "-c", "user.email=a@example.invalid"}, args...)...); err != nil {
				k.t.Fatal(err)
			}
		}
		must("", "init", "--quiet", "--bare", "--initial-branch=main", remote)
		must("", "init", "--quiet", "--initial-branch=main", person)
		if err := os.WriteFile(filepath.Join(person, "go.sum"), []byte("one\n"), 0o600); err != nil {
			k.t.Fatal(err)
		}
		must(person, "add", ".")
		must(person, "commit", "--quiet", "-m", "start")
		must(person, "push", "--quiet", remote, "main")
		clone := k.dirs().CloneDir(k.cfg, name)
		if err := git.Clone(ctx, clone, remote, ""); err != nil {
			k.t.Fatal(err)
		}
		if _, err := (git.Git{Dir: clone}).Worktree(ctx, k.dirs().RepoDir("ENG-1", name), "main"); err != nil {
			k.t.Fatal(err)
		}
	}
}

func TestCoreBegin(t *testing.T) {
	k, cl := newStage(t)
	var out struct {
		From    string            `json:"from"`
		To      string            `json:"to"`
		Record  core.Record       `json:"record"`
		Before  jsontext.Value    `json:"before"`
		Working bool              `json:"working"`
		Checks  bool              `json:"checks"`
		Facts   map[string]string `json:"facts"`
	}
	in := func() map[string]any {
		return map[string]any{"issue": "ENG-1", "stage": cl.Stage, "workflow": "builtin", "claim": cl}
	}
	cl.State = "inbox"
	if log, code := k.task("begin", in(), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, log)
	}
	if out.From != "inbox" || out.To != "planning" || out.Record.Stage != "plan" || out.Record.Attempts["plan"] != 1 || len(out.Record.Resumes) != 0 ||
		out.Record.V != 1 || out.Record.Issue != "ENG-1" || string(out.Before) != "null" ||
		out.Facts["agent"] != "claude opus high" || out.Facts["stage"] != "plan" || out.Facts["run"] != stageRun {
		t.Errorf("got %+v", out)
	}
	// A stage that goes on is in its working state, and its resumes count.
	cl.State, cl.Attempt, cl.Resumes = "planning", 2, 1
	extra := in()
	extra["record"] = core.Record{V: 1, Issue: "ENG-1", Stage: "plan", Attempts: map[string]int{"plan": 2, "dev": 1}, Rounds: map[string]int{"review": 1}, Blockers: []string{"ENG-7"}}
	if log, code := k.task("begin", extra, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, log)
	}
	if out.To != "" || out.Record.Attempts["plan"] != 2 || out.Record.Attempts["dev"] != 1 || out.Record.Resumes["plan"] != 1 ||
		out.Record.Rounds["review"] != 1 || out.Record.Blockers != nil || out.Facts["stage"] != "plan, attempt 2" || !strings.Contains(string(out.Before), "ENG-7") {
		t.Errorf("got %+v", out)
	}
	// A worker may be there still, of this attempt.
	for attempt, want := range map[int]bool{1: false, 2: true} {
		step := core.Step{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: attempt, ID: "tasks", Status: core.StepRunning}
		extra["steps"] = map[string]any{step.Key(): step}
		if log, code := k.task("begin", extra, &out); code != 0 || out.Working != want {
			t.Errorf("attempt %d: working %v, exit %d: %s", attempt, out.Working, code, log)
		}
	}
	// A stage without a working state stays where it is.
	cl.Stage, cl.State = "plan_review", "plan_review"
	if log, code := k.task("begin", in(), &out); code != 0 || out.From != "plan_review" || out.To != "" {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	for want, edit := range map[string]func(c *core.Claim, in map[string]any){
		`the claim of ENG-1 is of the run "other"`:        func(c *core.Claim, _ map[string]any) { c.Run = "other" },
		"kv holds no claim of ENG-1":                      func(c *core.Claim, _ map[string]any) { c.Issue = "ENG-2" },
		"that this version reads":                         func(c *core.Claim, _ map[string]any) { c.V = 2 },
		"is of the stage plan, and this is the stage dev": func(_ *core.Claim, in map[string]any) { in["stage"] = "dev" },
		"is of the workflow builtin, and this is chore":   func(_ *core.Claim, in map[string]any) { in["workflow"] = "chore" },
		"expects the state todo":                          func(c *core.Claim, _ map[string]any) { c.State = "todo" },
		"the stage qa is not in opstruss-flow.yaml":       func(c *core.Claim, in map[string]any) { c.Stage, in["stage"] = "qa", "qa" },
		`"../ENG-1" is not the key of an issue`:           func(_ *core.Claim, in map[string]any) { in["issue"] = "../ENG-1" },
	} {
		_, c := newStage(t)
		bad := map[string]any{"issue": "ENG-1", "stage": "plan", "workflow": "builtin"}
		edit(&c, bad)
		bad["claim"] = c
		if log, code := k.task("begin", bad, nil); code != 1 || !strings.Contains(log, want) {
			t.Errorf("exit %d: %s; want %s", code, log, want)
		}
	}
}

func TestCoreGit(t *testing.T) {
	k, _ := newStage(t)
	k.in["credentials"].(map[string]string)["coder_key"] = "key"
	for want, in := range map[string]map[string]any{
		`no repository "app"`:                                                   {"repo": "app", "op": "worktree", "issue": "ENG-1"},
		`"x" is not the key of an issue`:                                        {"repo": "source", "op": "worktree", "issue": "x"},
		`"push" is not a change of a clone`:                                     {"repo": "source", "op": "push", "issue": "ENG-1"},
		"the identity coder-bot: github: the private key of the app is not PEM": {"repo": "source", "op": "worktree", "issue": "ENG-1"},
	} {
		if log, code := k.task("git", in, nil); code != 1 || !strings.Contains(log, want) {
			t.Errorf("exit %d: %s; want %s", code, log, want)
		}
	}
	for url, want := range map[string]string{"git@github.com:acme/app.git": "https://github.com/acme/app.git", "https://github.com/acme/app": "https://github.com/acme/app.git"} {
		if got := workspace.HTTPS(url); got != want {
			t.Errorf("%s: %s", url, got)
		}
	}
}

// TestCoreFolderOfWorker leaves the folder of a role alone while a worker
// may be in it.
func TestCoreFolderOfWorker(t *testing.T) {
	k, cl := newStage(t)
	k.worktrees()
	issue := filepath.Join(k.dirs().RoleDir("ENG-1", "planner"), "specs", "ENG-1", "issue.md")
	for status, want := range map[core.StepStatus]bool{core.StepRunning: false, core.StepWaiting: false, core.StepAsked: true, core.StepDone: true} {
		if err := os.RemoveAll(filepath.Dir(issue)); err != nil {
			t.Fatal(err)
		}
		step := core.Step{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: 1, ID: "tasks", Status: status}
		log, code := k.task("folder", map[string]any{"issue": "ENG-1", "stage": "plan", "claim": cl, "steps": map[string]any{step.Key(): step}}, nil)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, log)
		}
		if _, err := os.Stat(issue); (err == nil) != want || strings.Contains(log, "a worker may be at the step tasks") == want {
			t.Errorf("%s: %v: %s", status, err, log)
		}
	}
	// One of another attempt is over.
	step := core.Step{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: 2, ID: "tasks", Status: core.StepRunning}
	if log, code := k.task("folder", map[string]any{"issue": "ENG-1", "stage": "plan", "claim": cl, "steps": map[string]any{step.Key(): step}}, nil); code != 0 || strings.Contains(log, "a worker") {
		t.Errorf("exit %d: %s", code, log)
	}
}

// TestCoreFolder makes the folder of a role, and runs the setup of the
// repositories in scope for one that writes code: once, and again when a
// file of it changed.
func TestCoreFolder(t *testing.T) {
	k, cl := newStage(t)
	k.worktrees()
	log, code := k.task("folder", map[string]any{"issue": "ENG-1", "stage": "plan", "claim": cl}, nil)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, log)
	}
	b, err := os.ReadFile(filepath.Join(k.dirs().RoleDir("ENG-1", "planner"), "specs", "ENG-1", "issue.md"))
	if err != nil || !strings.Contains(string(b), "Empty config panics") || strings.Contains(log, "setup") {
		t.Errorf("%s, %v: %s", b, err, log)
	}
	// The developer, whose repositories have a setup that counts.
	ran := filepath.Join(t.TempDir(), "ran")
	setup := func(script string) {
		for _, r := range k.cfg.Repos {
			r.Setup, r.SetupFiles = []string{"sh", "-c", script}, []string{"go.sum", "none.txt"}
		}
		b, err := json.Marshal(k.cfg)
		if err != nil {
			t.Fatal(err)
		}
		var cfg any
		if err := json.Unmarshal(b, &cfg); err != nil {
			t.Fatal(err)
		}
		k.in["config"] = cfg
	}
	// It gets the slot, and not the inputs of the task.
	t.Setenv("INPUT_CREDENTIALS", `{"linear":"lin_api_x"}`)
	setup("basename $PWD >> " + ran + "; echo slot $OPSTRUSS_FLOW_SLOT; env")
	cl.Stage, cl.State = "dev", "in_progress"
	in := map[string]any{"issue": "ENG-1", "stage": "dev", "claim": cl}
	counts := func(want string, scope ...string) {
		t.Helper()
		in["record"] = core.Record{V: 1, Issue: "ENG-1", Scope: scope}
		if log, code = k.task("folder", in, nil); code != 0 {
			t.Fatalf("exit %d: %s", code, log)
		}
		if b, _ := os.ReadFile(ran); strings.Join(strings.Fields(string(b)), " ") != want {
			t.Errorf("setup ran in %q, want %q", b, want)
		}
	}
	counts("source", "source")
	if !strings.Contains(log, "slot 1\n") || strings.Contains(log, "lin_api_x") || strings.Contains(log, "OPSTRUSS_INPUTS") {
		t.Errorf("log %s", log)
	}
	counts("source", "source")
	counts("source catalog")
	if err := os.WriteFile(filepath.Join(k.dirs().RepoDir("ENG-1", "source"), "go.sum"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	counts("source catalog source")
	// One that fails ends the stage, which finish tells.
	setup("echo broken >&2; exit 3")
	if log, code = k.task("folder", in, nil); code != 1 || !strings.Contains(log, "setup of catalog: sh -c") || !strings.Contains(log, "exit status 3: broken") {
		t.Errorf("exit %d: %s", code, log)
	}
	k.linear.Edit(func(d *lineartest.Data) { d.Issue("ENG-1").State = "state-in_progress" })
	var out finished
	if log, code = k.task("finish", map[string]any{"issue": "ENG-1", "stage": "dev", "claim": cl, "outcome": "failure"}, &out); code != 0 ||
		out.End != endStop || !strings.Contains(out.Stopped.Reason, "folder: setup of catalog: ") {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
}

func TestCoreFinish(t *testing.T) {
	k, cl := newStage(t)
	k.worktrees()
	rec := core.Record{V: 1, Issue: "ENG-1", Stage: "plan", Attempts: map[string]int{"plan": 1}, Since: time.Now().UTC()}
	docs := filepath.Join(k.dirs().RoleDir("ENG-1", "planner"), "specs", "ENG-1")
	prepare := func() {
		t.Helper()
		if log, code := k.task("folder", map[string]any{"issue": "ENG-1", "stage": cl.Stage, "claim": cl, "record": rec}, nil); code != 0 {
			t.Fatalf("exit %d: %s", code, log)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(docs, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(outcome string) (out finished, log string) {
		t.Helper()
		log, code := k.task("finish", map[string]any{"issue": "ENG-1", "stage": cl.Stage, "claim": cl, "record": rec, "outcome": outcome}, &out)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, log)
		}
		return out, log
	}
	prepare()
	if out, log := finish("cancelled"); out.End != endLeave || !strings.Contains(log, "dispatch decides") {
		t.Errorf("%+v: %s", out, log)
	}
	if out, _ := finish("failure"); out.End != endStop || out.Keep || out.Stopped.Run != stageRun || out.Stopped.Stage != "plan" ||
		out.Stopped.Reason != "a step of the workflow builtin failed; opstruss runs "+stageRun+" shows which" || string(out.Mark) != "null" {
		t.Errorf("%+v", out)
	}
	// A person moved the issue meanwhile, so nothing is said of it.
	k.linear.Edit(func(d *lineartest.Data) { d.Issue("ENG-1").State = "state-todo" })
	if out, log := finish("failure"); out.End != endLeave || !strings.Contains(log, "is not in planning any more") {
		t.Errorf("%+v: %s", out, log)
	}
	k.linear.Edit(func(d *lineartest.Data) { d.Issue("ENG-1").State = "state-planning" })
	if out, _ := finish("success"); out.End != endStop || out.Stopped.Reason != "the workflow builtin ran no step: run-stage in opstruss.yaml has no block for it" {
		t.Errorf("%+v", out)
	}
	if err := os.WriteFile(filepath.Join(k.dirs().OwnDir("ENG-1"), "ran"), []byte(stageRun), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := finish("success"); out.End != endStop || out.Stopped.Reason != "the stage plan ended without specs/ENG-1/result.json" {
		t.Errorf("%+v", out)
	}
	// What a step kept of its end says what becomes of the stage.
	cl.Worker = "ctx_1"
	for kind, want := range map[string]string{core.EndCut: endLeave, core.EndPaused: endLeave, core.EndWaiting: endStop, "": endStop} {
		if err := writeEnding(k.dirs(), "ENG-1", ending{Run: stageRun, Task: "the step tasks", Reason: "why", Kind: kind}); err != nil {
			t.Fatal(err)
		}
		out, log := finish("failure")
		waits := kind == core.EndWaiting
		if out.End != want || out.Keep != waits || want == endStop && (out.Stopped.Reason != "the step tasks: why" || (out.Stopped.Worker == "ctx_1") != waits) ||
			want == endLeave && !strings.Contains(log, "ENG-1 goes on by itself: why") {
			t.Errorf("%q: %+v: %s", kind, out, log)
		}
	}
	// Not what another run kept.
	if err := writeEnding(k.dirs(), "ENG-1", ending{Run: "other", Reason: "why", Kind: core.EndCut}); err != nil {
		t.Fatal(err)
	}
	if out, _ := finish("failure"); out.End != endStop || !strings.Contains(out.Stopped.Reason, "a step of the workflow builtin failed") {
		t.Errorf("%+v", out)
	}
	write("result.json", `{"verdict":"pass","sumary":"x"}`)
	if out, _ := finish("success"); out.End != endStop || out.Stopped.Reason != "result.json: unknown key sumary" {
		t.Errorf("%+v", out)
	}
	write("spec.md", "# Spec\n")
	write("plan.md", "# Plan\n")
	write("result.json", `{"verdict":"pass","summary":"x","issue_type":"bug","scope":["source"],"actions":[{"type":"comment","body":"look"}]}`)
	for range 2 {
		// The second is of a finish that was cut off.
		out, log := finish("success")
		if out.End != endMove || out.From != "planning" || out.To != "plan_review" || out.Type != "bug" || !slices.Equal(out.Record.Scope, []string{"source"}) ||
			!out.Record.Since.IsZero() || out.Facts["state"] != "pass, now in plan_review" || !strings.Contains(string(out.Before), `"plan":1`) {
			t.Errorf("%+v: %s", out, log)
		}
		if len(out.Posts) != 2 || out.Posts[0].Vars["text"] != "look" || out.Posts[1].Message != "spec" || out.Posts[1].Vars["plan"] != "# Plan" {
			t.Errorf("posts %+v", out.Posts)
		}
	}
	if b, err := os.ReadFile(filepath.Join(k.dirs().SpecsDir("ENG-1"), "spec.md")); err != nil || string(b) != "# Spec\n" {
		t.Errorf("%s, %v", b, err)
	}
	write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	k.in["steps"] = map[string]any{"step-eng-1-plan-1-tasks": core.Step{V: 1, Issue: "ENG-1", Stage: "plan", Attempt: 1, ID: "tasks",
		Work: []core.StepWork{{Usage: runner.Usage{"opus": {Input: 1000, Output: 500}}}}}}
	write("spec.md", "# Half a spec\n")
	if out, _ := finish("success"); out.End != endStop || !out.Keep || out.Stopped.Reason != "the stage plan needs an answer: Which?" ||
		out.Stopped.Worker != "ctx_1" || out.Stopped.Tokens != "plan 1.5k" || out.Facts["tokens"] != "plan 1.5k" {
		t.Errorf("%+v", out)
	}
	// What the role may not change stops the issue, and nothing is taken.
	write("spec.md", "# Other\n")
	write("result.json", `{"verdict":"pass","summary":"x"}`)
	if err := os.WriteFile(filepath.Join(k.dirs().RepoDir("ENG-1", "source"), "new.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := finish("success"); out.End != endStop || !strings.Contains(out.Stopped.Reason, "in source: ?? new.txt") {
		t.Errorf("%+v", out)
	}
	if b, _ := os.ReadFile(filepath.Join(k.dirs().SpecsDir("ENG-1"), "spec.md")); string(b) != "# Spec\n" {
		t.Errorf("spec.md %s", b)
	}
	// A role that writes code passes with a change only.
	if err := os.Remove(filepath.Join(k.dirs().RepoDir("ENG-1", "source"), "new.txt")); err != nil {
		t.Fatal(err)
	}
	cl.Stage, cl.State = "dev", "in_progress"
	docs = filepath.Join(k.dirs().RoleDir("ENG-1", "developer"), "specs", "ENG-1")
	for _, r := range k.cfg.Repos {
		r.Setup = nil
	}
	b, _ := json.Marshal(k.cfg)
	var cfg any
	_ = json.Unmarshal(b, &cfg)
	k.in["config"] = cfg
	prepare()
	write("result.json", `{"verdict":"pass","summary":"x"}`)
	if out, _ := finish("success"); out.End != endStop || out.Stopped.Reason != "the stage dev passed, and changed nothing in any repository" {
		t.Errorf("%+v", out)
	}
	write("result.json", `{"verdict":"needs_input","summary":"Which?"}`)
	if out, _ := finish("success"); out.End != endStop || !out.Keep || out.Stopped.Reason != "the stage dev needs an answer: Which?" {
		t.Errorf("%+v", out)
	}
}
