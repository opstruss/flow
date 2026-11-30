package plugin

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/runner/orca/orcatest"
	"github.com/opstruss/flow/internal/version"
)

// orcaTask is a workspace whose runner is a fake of Orca.
type orcaTask struct {
	*tick
	dir string
	in  map[string]any
}

func newOrcaTask(t *testing.T, workers ...[]orcatest.Event) *orcaTask {
	t.Helper()
	k, _ := newStage(t)
	o := &orcaTask{tick: k, dir: t.TempDir()}
	if err := orcatest.Script(o.dir, workers...); err != nil {
		t.Fatal(err)
	}
	orcaExec = func(_ context.Context, args []string) ([]byte, []byte, error) {
		var out bytes.Buffer
		if code := (orcatest.Orca{Dir: o.dir}).Run(args, &out); code != 0 {
			return out.Bytes(), nil, fmt.Errorf("exit status %d", code)
		}
		return out.Bytes(), nil, nil
	}
	t.Cleanup(func() { orcaExec = nil })
	folder := k.dirs().RoleDir("ENG-1", "planner")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(t.TempDir(), "prompt.md")
	if err := os.WriteFile(prompt, []byte("Do it.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.in = map[string]any{"issue": "ENG-1", "title": "ENG-1 plan: specify", "folder": folder, "prompt": prompt, "request": "q1", "run_request": "q0",
		"settings": config.Resolved{Agent: "claude-gateway", Kind: "claude", Model: "sonnet", Effort: "medium"}, "since": time.Now().UTC()}
	k.in["credentials"] = map[string]string{"gateway_token": "gw-secret"}
	return o
}

// run runs a task of the plugin runner, and reads its outputs.
func (o *orcaTask) run(name string, extra map[string]any) (out map[string]any, log string, code int) {
	o.t.Helper()
	in := maps.Clone(o.tick.in)
	maps.Copy(in, o.in)
	maps.Copy(in, extra)
	inputs(o.t, in)
	file := filepath.Join(o.t.TempDir(), "output")
	o.t.Setenv("OPSTRUSS_OUTPUT", file)
	code, log = call("--catalog", version.Version, "runner", name)
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &out); err != nil {
			o.t.Fatalf("%v: %s", err, b)
		}
	}
	return out, log, code
}

func (o *orcaTask) ok(name string, extra map[string]any) map[string]any {
	o.t.Helper()
	out, log, code := o.run(name, extra)
	if code != 0 {
		o.t.Fatalf("%s: exit %d: %s", name, code, log)
	}
	return out
}

// TestRunnerTasks runs a step from its start to its end, as the component
// does.
func TestRunnerTasks(t *testing.T) {
	o := newOrcaTask(t, []orcatest.Event{{Transcript: []orcatest.Message{{ID: "m1", Model: "sonnet", Input: 3, Output: 40}}},
		{Approval: &orcatest.Approval{Tool: "Bash", Detail: "mkdir /x"}}, {Done: "succeeded", Body: "Wrote it."}})
	handle := o.ok("coordinator", nil)["handle"]
	if again := o.ok("coordinator", map[string]any{"handle": handle})["handle"]; handle == "" || again != handle {
		t.Errorf("handles %v and %v", handle, again)
	}
	o.in["coordinator"] = handle
	started := o.ok("start", nil)
	// A start again gives the same worker in the same Run.
	if again := o.ok("start", map[string]any{"orca_run": started["orca_run"]}); again["worker"] != started["worker"] || again["orca_run"] != started["orca_run"] || started["worker"] == "" {
		t.Errorf("started %v, then %v", started, again)
	}
	env := filepath.Join(o.in["folder"].(string), ".claude", "settings.local.json")
	if b, err := os.ReadFile(env); err != nil || !strings.Contains(string(b), `"ANTHROPIC_AUTH_TOKEN":"gw-secret"`) || !strings.Contains(string(b), "gateway.example.invalid") {
		t.Errorf("env %s, %v", b, err)
	}
	st := orcatest.Read(o.dir)
	if w := st.Workers[started["worker"].(string)]; w.Start["model"] != "sonnet" || w.Start["task-title"] != "ENG-1 plan: specify" || w.Start["spec-file"] != o.in["prompt"] || st.Starts != 1 {
		t.Errorf("started %+v", w)
	}
	maps.Copy(o.in, started)
	res := o.ok("wait", nil)
	if res["status"] != "done" || res["summary"] != "Wrote it." || res["reset_at"] != "" || !slices.Equal(res["denied"].([]any), []any{"Bash: mkdir /x"}) {
		t.Errorf("got %v", res)
	}
	usage := o.ok("end", nil)["usage"].(map[string]any)["sonnet"].(map[string]any)
	if usage["output"] != 40.0 || usage["cache_read"] != 100.0 {
		t.Errorf("used %v", usage)
	}
	if _, err := os.Stat(env); err == nil {
		t.Error("the env of the agent is left in the folder")
	}
	o.ok("release", nil)
	o.ok("stop", nil)
	o.ok("forget", nil)
	if st := orcatest.Read(o.dir); !st.Workers[started["worker"].(string)].Released || st.Repos[o.in["folder"].(string)] != "" {
		t.Errorf("got %+v", st.Workers)
	}
}

func TestRunnerErrors(t *testing.T) {
	o := newOrcaTask(t, nil)
	o.in["coordinator"] = o.ok("coordinator", nil)["handle"]
	fails := func(name, want string, extra map[string]any) {
		t.Helper()
		if _, log, code := o.run(name, extra); code != 1 || !strings.Contains(log, want) {
			t.Errorf("exit %d: %s; want %s", code, log, want)
		}
	}
	fails("start", "needs request and run_request", map[string]any{"request": ""})
	fails("start", "/tmp is not a folder of ENG-1", map[string]any{"folder": "/tmp"})
	fails("start", "no secret gateway_token in credentials of the unit flow in opstruss.yaml, which agents.claude-gateway.env.ANTHROPIC_AUTH_TOKEN names", map[string]any{"credentials": map[string]string{}})
	fails("start", `no agent "none"`, map[string]any{"settings": config.Resolved{Agent: "none"}})
	fails("wait", "no worker", map[string]any{"orca_run": "run_1"})
	fails("release", "no worker", nil)
	fails("forget", "no folder", map[string]any{"folder": ""})
	// What fails a start is told by finish, and an Orca that does not run
	// is not taken for a failure.
	stage := stageTask{dirs: o.dirs(), issue: "ENG-1", run: stageRun}
	if e, ok := stage.ending(); !ok || e.Task != "" || e.Reason != "no worker" || e.Kind != "" {
		t.Errorf("ending %+v", e)
	}
	orcatest.Edit(o.dir, func(s *orcatest.State) { s.Down = true })
	for _, name := range []string{"coordinator", "start", "wait"} {
		fails(name, "Orca is not running", map[string]any{"orca_run": "run_1", "worker": "ctx_1", "handle": o.in["coordinator"]})
		if e, ok := stage.ending(); !ok || e.Kind != core.EndPaused || !strings.HasPrefix(e.Reason, "orca ") {
			t.Errorf("%s: ending %+v", name, e)
		}
	}
	// Its tokens are not counted then, which is no failure.
	if out, log, code := o.run("end", nil); code != 0 || len(out["usage"].(map[string]any)) != 0 || !strings.Contains(log, "could not count the tokens") {
		t.Errorf("exit %d: %v: %s", code, out, log)
	}
}
