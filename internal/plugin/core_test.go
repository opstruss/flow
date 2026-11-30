package plugin

import (
	"context"
	"encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
	"github.com/opstruss/flow/internal/version"
)

// tick is a workspace for a tick of dispatch: its folders, a fake of
// Linear, a fake opstruss that lists runs, and the inputs of the task.
type tick struct {
	t      *testing.T
	cfg    *config.Config
	root   string
	work   string
	linear *lineartest.Server
	in     map[string]any
	runs   string
}

func newTick(t *testing.T) *tick {
	t.Helper()
	b, err := os.ReadFile("../config/testdata/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	var states [][2]string
	for _, s := range cfg.States {
		states = append(states, [2]string{s.Key, s.Type})
	}
	data, applied := lineartest.NewData(cfg.Tracker.Team, states)
	applied.Digest = cfg.Digest(config.UnitTracker, "")
	for name := range cfg.Types {
		applied.Labels["type"][name] = data.LabelID("type:" + name)
	}
	repos, identities := map[string]any{}, map[string]any{}
	for name := range cfg.Repos {
		repos[name] = map[string]any{"digest": cfg.Digest(config.UnitRepo, name), "path": "/clones/" + name}
	}
	for name := range cfg.Identities {
		identities[name] = map[string]any{"digest": cfg.Digest(config.UnitIdentity, name), "login": name}
	}
	k := &tick{t: t, cfg: cfg, root: t.TempDir(), linear: lineartest.New(data), runs: `{"stack":"default","runs":[]}`}
	k.in = map[string]any{
		"root":        k.root,
		"credentials": map[string]string{"linear": lineartest.Key},
		"tracker":     applied,
		"repos":       repos,
		"identities":  identities,
		"skill":       map[string]any{"digest": cfg.Digest(config.UnitSkill, "")},
	}
	state := t.TempDir()
	k.work = filepath.Join(state, "opstruss-flow", "product")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("OPSTRUSS_PROJECT", "product")
	t.Setenv("OPSTRUSS_STACK", "default")
	old := linearURL
	linearURL = k.linear.Start(t)
	t.Cleanup(func() { linearURL = old })
	return k
}

// opstruss puts a fake opstruss in PATH, which answers runs with k.runs
// and keeps its arguments.
func (k *tick) opstruss() (args string) {
	k.t.Helper()
	dir := k.t.TempDir()
	args = filepath.Join(dir, "args")
	script := "#!/bin/sh\necho \"$*\" >> " + args + "\ncat <<'EOF'\n" + k.runs + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(dir, "opstruss"), []byte(script), 0o755); err != nil {
		k.t.Fatal(err)
	}
	k.t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

// folder makes the folder of an issue in work_dir.
func (k *tick) folder(issue string) {
	k.t.Helper()
	if err := os.MkdirAll(filepath.Join(k.work, "worktrees", issue), 0o755); err != nil {
		k.t.Fatal(err)
	}
}

// spec writes documents of an issue in the workspace.
func (k *tick) spec(issue string, docs ...string) {
	k.t.Helper()
	dir := filepath.Join(k.root, "specs", issue)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		k.t.Fatal(err)
	}
	for _, d := range docs {
		if err := os.WriteFile(filepath.Join(dir, d+".md"), []byte("# "+d+"\n"), 0o600); err != nil {
			k.t.Fatal(err)
		}
	}
}

// run runs dispatch, and gives its outputs, its log, and its exit code.
func (k *tick) run() (out struct {
	core.Writes
	Wait string `json:"wait"`
}, log string, code int) {
	k.t.Helper()
	log, code = k.task("dispatch", nil, &out)
	return out, log, code
}

// task runs a task of the plugin core with the inputs of the tick and
// extra, and reads its outputs into out.
func (k *tick) task(name string, extra map[string]any, out any) (log string, code int) {
	k.t.Helper()
	return k.taskOf("core", name, extra, out)
}

// taskOf runs a task of another plugin.
func (k *tick) taskOf(plugin, name string, extra map[string]any, out any) (log string, code int) {
	k.t.Helper()
	in := maps.Clone(k.in)
	maps.Copy(in, extra)
	inputs(k.t, in)
	file := filepath.Join(k.t.TempDir(), "output")
	k.t.Setenv("OPSTRUSS_OUTPUT", file)
	code, log = call("--catalog", version.Version, plugin, name)
	if code == 0 && out != nil {
		b, err := os.ReadFile(file)
		if err != nil {
			k.t.Fatal(err)
		}
		if err := json.Unmarshal(b, out, json.RejectUnknownMembers(true)); err != nil {
			k.t.Fatalf("%v: %s", err, b)
		}
	}
	return log, code
}

// TestDispatch runs a tick over issues in every kind of state, and reads
// what it decides from the tracker, kv, the runs, the folders, and the
// documents.
func TestDispatch(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) {
		d.Add("ENG-1", "inbox", "flow:run")
		d.Add("ENG-2", "ready_to_dev", "flow:run", "type:chore", "profile:deep")
		d.Add("ENG-3", "in_progress", "flow:run")
		d.Add("ENG-4", "todo", "flow:run")
		d.Add("ENG-5", "done")
		d.Add("ENG-6", "inbox")
		d.Add("ENG-7", "ready_to_dev", "flow:run")
	})
	k.spec("ENG-2", "spec", "plan", "tasks")
	k.folder("ENG-5")
	k.folder("OPS-1")
	started := time.Now().Add(-time.Hour).UTC()
	resume := core.Claim{V: 1, Issue: "ENG-3", Stage: "dev", Workflow: "builtin", Attempt: 2, Run: "20261129T100000Z-aaaa", State: "in_progress", Started: started}
	moved := core.Claim{V: 1, Issue: "ENG-4", Stage: "plan", Workflow: "builtin", Attempt: 1, Run: "20261129T100000Z-bbbb", State: "planning", Started: started}
	k.in["claims"] = map[string]any{"claim-eng-3": resume, "claim-eng-4": moved}
	k.in["records"] = map[string]any{"issue-eng-2": core.Record{V: 1, Issue: "ENG-2", Stage: "dev", Attempts: map[string]int{"dev": 1}}}
	k.runs = `{"stack":"default","runs":[{"run":"20261129T100000Z-bbbb","status":"running"},{"run":"20261129T100000Z-aaaa","status":"finished","outcome":"failure","exit_code":1}]}`
	args := k.opstruss()
	k.cfg.Limits.ActiveIssues = 3
	out, log, code := k.run()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, log)
	}
	// Three stages at once: the one that moved still runs, the one that
	// goes on, and the lowest stage of the two that could start.
	if got := slices.Sorted(maps.Keys(out.Start)); !slices.Equal(got, []string{"eng-2", "eng-3"}) {
		t.Errorf("start %v\n%s", got, log)
	}
	if got := out.Start["eng-2"]; got.Claim.Stage != "dev" || got.Claim.Workflow != "dev-chore" || got.Claim.Attempt != 2 ||
		got.Claim.Settings.Model != "opus" || got.Claim.State != "ready_to_dev" || string(got.Before) != "null" || time.Since(got.Claim.Started) > time.Minute {
		t.Errorf("claim %+v", got)
	}
	if got := out.Start["eng-3"]; got.Claim.Attempt != 2 || got.Claim.Resumes != 1 || got.Claim.Run != "" || !strings.Contains(string(got.Before), "aaaa") {
		t.Errorf("resume %+v", got)
	}
	if got := out.Cancel["eng-4"]; got.Run != "20261129T100000Z-bbbb" || len(out.Cancel) != 1 {
		t.Errorf("cancel %+v", out.Cancel)
	}
	if len(out.End) != 0 || len(out.Reinstall) != 0 || out.Wait != "" {
		t.Errorf("got %+v", out)
	}
	for _, want := range []string{
		"ENG-1: hold plan: no room: limits.active_issues\n",
		"ENG-2: claim dev, attempt 2, claude opus high\n",
		"ENG-3: resume dev, attempt 2,",
		"ENG-4: cancel plan: the issue moved while the stage ran\n",
		"ENG-5: cleanup\n",
		"ENG-7: otherwise dev to inbox: specs/ENG-7/ lacks spec, plan, tasks\n",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "ENG-6") || strings.Contains(log, "OPS-1") {
		t.Errorf("the log has issues that dispatch leaves:\n%s", log)
	}
	if b, _ := os.ReadFile(args); string(b) != "-C "+k.root+" --stack default runs --limit 0 --json\n" {
		t.Errorf("opstruss %s", b)
	}
	if n := len(k.linear.Requests()); n != 1 {
		t.Errorf("%d requests", n)
	}
}

// TestRunStates reads how a run ended from its record.
func TestRunStates(t *testing.T) {
	k := newTick(t)
	k.runs = `{"stack":"default","runs":[
	  {"run":"a","status":"running"},
	  {"run":"b","status":"finished","outcome":"success","exit_code":0},
	  {"run":"c","status":"finished","outcome":"cancelled","reason":"interrupted","exit_code":1},
	  {"run":"d","status":"finished","outcome":"cancelled","reason":"signal","exit_code":143},
	  {"run":"e","status":"finished","outcome":"cancelled","reason":"requested","exit_code":1},
	  {"run":"f","status":"finished","outcome":"cancelled","reason":"of a later version","exit_code":1}]}`
	k.opstruss()
	got, err := runStates(context.Background(), k.root)
	want := map[string]core.RunState{"a": core.RunAlive, "b": core.RunDead, "c": core.RunCut, "d": core.RunCut, "e": core.RunCancelled, "f": core.RunDead}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
	t.Setenv("OPSTRUSS_STACK", "")
	if _, err := runStates(context.Background(), k.root); err == nil {
		t.Error("runs of no stack")
	}
}

// TestDispatchQuiet asks opstruss for nothing while there is no claim.
func TestDispatchQuiet(t *testing.T) {
	k := newTick(t)
	args := k.opstruss()
	out, log, code := k.run()
	if code != 0 || len(out.Start)+len(out.End)+len(out.Cancel)+len(out.Reinstall) != 0 {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	if _, err := os.Stat(args); err == nil {
		t.Error("opstruss ran without a claim")
	}
}

// TestDispatchFinishFailed goes on with a stage whose run failed while it
// finished, and says why once it did too often.
func TestDispatchFinishFailed(t *testing.T) {
	for resumes, want := range map[int]string{0: "ENG-1: resume dev, attempt 1,", 3: "ENG-1: stop dev"} {
		k := newTick(t)
		k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "in_progress", "flow:run") })
		k.runs = `{"stack":"default","runs":[{"run":"20261129T100000Z-aaaa","status":"finished","outcome":"failure","exit_code":1}]}`
		k.opstruss()
		k.in["claims"] = map[string]any{"claim-eng-1": core.Claim{V: 1, Issue: "ENG-1", Stage: "dev", Workflow: "builtin", Attempt: 1,
			Run: "20261129T100000Z-aaaa", State: "in_progress", Started: time.Now().Add(-time.Hour), Resumes: resumes}}
		if err := writeEnding(k.dirs(), "ENG-1", ending{Run: "20261129T100000Z-aaaa", Task: "git", Reason: "git push: no route to host"}); err != nil {
			t.Fatal(err)
		}
		_, log, code := k.run()
		if code != 0 || !strings.Contains(log, want) || !strings.Contains(log, "git: git push: no route to host") {
			t.Errorf("exit %d: %s", code, log)
		}
	}
}

// TestDispatchReinstall starts an issue over that a person set run on.
func TestDispatchReinstall(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "in_progress", "flow:run") })
	k.in["records"] = map[string]any{"issue-eng-1": core.Record{V: 1, Issue: "ENG-1", Stage: "rework", Attempts: map[string]int{"rework": 2},
		Rounds: map[string]int{"review": 5}, Resumes: map[string]int{"rework": 3}}}
	k.in["stopped"] = map[string]any{"stopped-eng-1": core.Stopped{V: 1, Issue: "ENG-1", Reason: "no", At: time.Now().Add(-time.Hour), Told: true}}
	out, log, code := k.run()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, log)
	}
	if got := out.Reinstall["eng-1"]; got.Record.Attempts["rework"] != 2 || len(got.Record.Rounds)+len(got.Record.Resumes) != 0 {
		t.Errorf("reinstall %+v", got)
	}
	if got := out.Start["eng-1"].Claim; got.Stage != "rework" || got.Attempt != 2 || got.Resumes != 0 {
		t.Errorf("claim %+v", got)
	}
}

// TestDispatchWaits does nothing while the tracker asked to wait.
func TestDispatchWaits(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "inbox", "flow:run") })
	k.linear.Fail(lineartest.Limited(600))
	out, log, code := k.run()
	if code != 0 || out.Wait != "10m0s" || len(out.Start) != 0 || !strings.Contains(log, "dispatch waits 10m0s") {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	k.in["waiting"] = "2026-11-30T10:00:00Z"
	out, log, code = k.run()
	if code != 0 || out.Wait != "" || len(out.Start) != 0 || !strings.Contains(log, "asked to wait") {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	if n := len(k.linear.Requests()); n != 1 {
		t.Errorf("%d requests: the second tick asked the tracker", n)
	}
}

// TestDispatchStale claims nothing while opstruss up has not applied the
// file.
func TestDispatchStale(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "inbox", "flow:run") })
	k.in["repos"].(map[string]any)["source"] = map[string]any{"digest": "sha256:old"}
	delete(k.in["identities"].(map[string]any), "second")
	out, log, code := k.run()
	if code != 0 || len(out.Start) != 0 || !strings.Contains(log, "ENG-1: hold plan: opstruss-flow.yaml changed since opstruss up applied it (repos.source, identities.second); run opstruss up -d") {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	// Without the ids of the tracker, nothing can be read.
	n := len(k.linear.Requests())
	k.in["tracker"] = map[string]any{}
	if _, log, code := k.run(); code != 1 || !strings.Contains(log, "opstruss up has not set the tracker up yet; run opstruss up -d") {
		t.Errorf("exit %d: %s", code, log)
	}
	k.in["tracker"] = map[string]any{"digest": k.cfg.Digest(config.UnitTracker, ""), "team": "team-eng"}
	if _, log, code := k.run(); code != 1 || !strings.Contains(log, "name no team, or no label run") {
		t.Errorf("exit %d: %s", code, log)
	}
	k.in["tracker"] = map[string]any{"digest": "sha256:old", "team": "team-eng"}
	if _, log, code := k.run(); code != 1 || !strings.Contains(log, "opstruss-flow.yaml changed since opstruss up applied it (tracker,") {
		t.Errorf("exit %d: %s", code, log)
	}
	if len(k.linear.Requests()) != n {
		t.Error("the tracker was asked")
	}
}

func TestDispatchErrors(t *testing.T) {
	k := newTick(t)
	k.in["credentials"] = map[string]string{}
	if _, log, code := k.run(); code != 1 || !strings.Contains(log, "no secret linear in credentials of the unit flow") {
		t.Errorf("exit %d: %s", code, log)
	}
	k.in["credentials"] = map[string]string{"linear": "wrong"}
	if _, log, code := k.run(); code != 1 || !strings.Contains(log, "AUTHENTICATION_ERROR") {
		t.Errorf("exit %d: %s", code, log)
	}
	// A claim that a later build wrote is left alone.
	k.in["credentials"] = map[string]string{"linear": lineartest.Key}
	k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "inbox", "flow:run") })
	k.in["claims"] = map[string]any{"claim-eng-1": map[string]any{"v": 2, "issue": "ENG-1"}}
	out, log, code := k.run()
	if code != 0 || len(out.Start)+len(out.End) != 0 || !strings.Contains(log, "ENG-1: hold: kv claim-eng-1: version 2") {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	// The runs cannot be read: nothing is decided from a guess.
	k.in["claims"] = map[string]any{"claim-eng-1": core.Claim{V: 1, Issue: "ENG-1", Stage: "plan", Run: "r1", State: "inbox"}}
	k.runs = "not JSON"
	k.opstruss()
	if _, log, code := k.run(); code != 1 || !strings.Contains(log, "opstruss runs") {
		t.Errorf("exit %d: %s", code, log)
	}
}
