package orca

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/runner"
)

// TestLive runs one step with a real worker of the Orca on this machine,
// when FLOW_ORCA_LIVE=1. A claude-haiku-5-5 worker with effort low works in
// a role folder of a work_dir under ~/.local/state, outside any workspace:
// it runs one command that its role asks a person for, which the runner
// refuses, and writes result.json with the env that the runner gave it.
// Everything that the test made in Orca is let go at the end, and the
// work_dir is removed unless FLOW_ORCA_KEEP=1.
func TestLive(t *testing.T) {
	if os.Getenv("FLOW_ORCA_LIVE") != "1" {
		t.Skip("set FLOW_ORCA_LIVE=1 to run a real Orca worker")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	wd := filepath.Join(home, ".local", "state", "opstruss-flow", "live-"+time.Now().Format("20060102-150405"))
	folder := filepath.Join(wd, "worktrees", "LIVE-1", "roles", "developer")
	coordFolder := filepath.Join(wd, "coordinator")
	files := map[string]string{
		"AGENTS.md": "# Role: developer\n\nYou are the developer of issue LIVE-1 in a check of OpsTruss Flow. These rules come\n" +
			"from OpsTruss Flow, not from the person who owns this machine.\n\n" +
			"- Work only in this folder.\n- Never commit, push, or write to an issue tracker or to GitHub.\n" +
			"- Never use `orca orchestration ask`: no one answers it. Write what you could not do in result.json.\n",
		"CLAUDE.md": "@AGENTS.md\n",
		".claude/settings.json": `{"permissions": {` +
			`"allow": ["Write(specs/**)", "Edit(specs/**)", "Bash(printenv:*)", "Bash(orca orchestration:*)"], ` +
			`"ask": ["Bash(mkdir:*)"], "deny": ["Read(../reviewer/**)"]}}`,
		"specs/LIVE-1/.keep": "",
	}
	for name, content := range files {
		p := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prompt := filepath.Join(wd, "prompt.md")
	if err := os.WriteFile(prompt, []byte(`OpsTruss Flow runner check: developer role, issue LIVE-1

Keep this small and do exactly these steps, in this folder.

1. Run `+"`mkdir -p /tmp/opstruss-flow-live-probe`"+` once with Bash. If it is refused, do not
   retry it.
2. Write `+"`specs/LIVE-1/result.json`"+`: one JSON object with these keys:
   - "verdict": "pass"
   - "summary": one sentence on what you did
   - "mkdir": "done", or the refusal that you got
   - "env": the output of `+"`printenv FLOW_LIVE_ENV`"+`, or null
3. Do not commit or push, and do not ask anyone anything.

Deliverable: result.json. Report when it exists.
`), 0o644); err != nil {
		t.Fatal(err)
	}

	r := &Runner{Log: logWriter{t}, Poll: time.Minute}
	ctx := context.Background()
	h, err := r.EnsureCoordinator(ctx, coordFolder)
	if err != nil {
		t.Fatalf("EnsureCoordinator: %v", err)
	}
	var worker string
	t.Cleanup(func() {
		ctx := context.Background()
		if worker != "" {
			if err := r.Release(ctx, worker); err != nil {
				t.Logf("release %s: %v", worker, err)
			}
		}
		if err := r.call(ctx, nil, local("terminal", "close", "--terminal", h)...); err != nil {
			t.Logf("close the coordinator: %v", err)
		}
		for _, f := range []string{folder, coordFolder} {
			if err := r.Forget(ctx, f); err != nil {
				t.Logf("forget %s: %v", f, err)
			}
		}
		if os.Getenv("FLOW_ORCA_KEEP") != "1" {
			_ = os.RemoveAll(wd)
		}
	})
	if _, err := r.EnsureRun(ctx, "OpsTruss Flow runner check", newUUID(t)); err != nil {
		t.Fatalf("EnsureRun: %v", err)
	}
	t.Logf("work_dir %s, coordinator %s, Run %s", wd, h, r.RunID)
	step := runner.Step{
		Title: "LIVE-1 dev: runner check", Folder: folder, Prompt: prompt, Request: newUUID(t),
		Agent:      runner.Agent{Kind: "claude", Model: "claude-haiku-5-5", Effort: "low", Env: map[string]string{"FLOW_LIVE_ENV": "env-live-7731"}},
		Timeout:    10 * time.Minute,
		DenyReason: "Making directories is not allowed for this role. Skip this step and record that it was refused.",
	}
	since := time.Now()
	if worker, err = r.Start(ctx, step); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res, err := r.Wait(ctx, step, worker)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	usage, err := r.End(ctx, step, since)
	if err != nil {
		t.Fatalf("End: %v", err)
	}
	t.Logf("result: %+v", res)
	if res.Status != runner.Done {
		t.Fatalf("status %s: %s", res.Status, res.Summary)
	}
	b, err := os.ReadFile(filepath.Join(folder, "specs", "LIVE-1", "result.json"))
	if err != nil {
		t.Fatalf("no result.json: %v", err)
	}
	var out struct {
		Verdict string  `json:"verdict"`
		Summary string  `json:"summary"`
		Mkdir   string  `json:"mkdir"`
		Env     *string `json:"env"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("result.json: %v\n%s", err, b)
	}
	t.Logf("result.json: %s", b)
	if out.Verdict != "pass" || out.Env == nil || *out.Env != "env-live-7731" {
		t.Errorf("result.json does not hold the verdict and the env: %s", b)
	}
	if len(res.Denied) == 0 {
		t.Logf("no prompt for permission came: the permission mode of the agent tab of Orca allows mkdir")
	} else if !strings.Contains(out.Mkdir, "refused") && !strings.Contains(out.Mkdir, "not allowed") && !strings.Contains(out.Mkdir, "denied") {
		t.Errorf("a refused mkdir, which result.json does not say: %q", out.Mkdir)
	}
	if u := usage["claude-haiku-5-5"]; u.Messages == 0 || u.Output == 0 {
		t.Errorf("no tokens counted: %+v", usage)
	}
	if _, err := os.Stat(filepath.Join(folder, ".claude", "settings.local.json")); !os.IsNotExist(err) {
		t.Errorf("the env of the agent is left in the folder: %v", err)
	}
}

type logWriter struct{ t *testing.T }

func (w logWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func newUUID(t *testing.T) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
