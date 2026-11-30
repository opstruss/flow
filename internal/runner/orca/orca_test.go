package orca

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/runner/orca/orcatest"
)

type (
	event             = orcatest.Event
	fakeApproval      = orcatest.Approval
	transcriptMessage = orcatest.Message
)

// TestMain makes the test binary the fake orca when FAKE_ORCA_DIR is set:
// the runner under test runs it as its orca.
func TestMain(m *testing.M) {
	if dir := os.Getenv("FAKE_ORCA_DIR"); dir != "" {
		os.Exit(orcatest.Orca{Dir: dir}.Run(os.Args[1:], os.Stdout))
	}
	os.Exit(m.Run())
}

// fixture is a work_dir with a role folder and a prompt, and a runner
// that runs the fake orca.
type fixture struct {
	t      *testing.T
	dir    string // the state of the fake orca
	folder string
	prompt string
	r      *Runner
	log    bytes.Buffer
}

func newFixture(t *testing.T, scripts ...[]event) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir()}
	work := t.TempDir()
	f.folder = filepath.Join(work, "worktrees", "ENG-1", "roles", "developer")
	f.prompt = filepath.Join(work, "prompt.md")
	if err := os.MkdirAll(f.folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.prompt, []byte("Do the task.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.script(scripts...)
	// The fake answers in this process: a process of a test binary built
	// with -race takes a second to start.
	f.r = &Runner{Poll: 50 * time.Millisecond, Log: &f.log, Exec: func(_ context.Context, args []string) ([]byte, []byte, error) {
		var out bytes.Buffer
		if code := (orcatest.Orca{Dir: f.dir}).Run(args, &out); code != 0 {
			return out.Bytes(), nil, fmt.Errorf("exit status %d", code)
		}
		return out.Bytes(), nil, nil
	}}
	ctx := context.Background()
	if _, err := f.r.EnsureCoordinator(ctx, filepath.Join(work, "coordinator")); err != nil {
		t.Fatalf("EnsureCoordinator: %v", err)
	}
	if _, err := f.r.EnsureRun(ctx, "ENG-1", "req-run"); err != nil {
		t.Fatalf("EnsureRun: %v", err)
	}
	return f
}

func (f *fixture) script(scripts ...[]event) {
	f.t.Helper()
	if err := orcatest.Script(f.dir, scripts...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) state() *orcatest.State { return orcatest.Read(f.dir) }

func (f *fixture) step(request string) runner.Step {
	return runner.Step{Title: "ENG-1 dev: implement", Folder: f.folder, Prompt: f.prompt, Request: request,
		Agent:   runner.Agent{Kind: "claude", Model: "sonnet", Effort: "medium"},
		Timeout: time.Minute}
}

// ended is how a step ended, with its worker and what it used.
type ended struct {
	runner.Result
	Worker string
	Usage  runner.Usage
}

// do runs a step from its start to its end.
func (f *fixture) do(ctx context.Context, s runner.Step) (res ended, err error) {
	since := time.Now()
	if res.Worker, err = f.r.Start(ctx, s); err != nil {
		return res, err
	}
	if res.Result, err = f.r.Wait(ctx, s, res.Worker); err != nil {
		return res, err
	}
	res.Usage, err = f.r.End(ctx, s, since)
	return res, err
}

func (f *fixture) run(s runner.Step) ended {
	f.t.Helper()
	res, err := f.do(context.Background(), s)
	if err != nil {
		f.t.Fatalf("%v\nlog:\n%s", err, f.log.String())
	}
	return res
}

func TestDone(t *testing.T) {
	f := newFixture(t, []event{
		{Transcript: []transcriptMessage{{ID: "m1", Model: "sonnet", Input: 3, Output: 40}, {ID: "m2", Model: "sonnet", Input: 2, Output: 5},
			{ID: "m0", Model: "sonnet", Input: 1000, Output: 1000, Old: true}}},
		{Done: "succeeded", Body: "Changed the greeting."},
	})
	s := f.step("req-1")
	s.Agent.Env = map[string]string{"FOO": "bar"}
	res := f.run(s)
	if res.Status != runner.Done || res.Summary != "Changed the greeting." || res.Worker == "" {
		t.Errorf("got %+v", res)
	}
	// Each message counts once, and the one before the step not at all.
	want := runner.Tokens{Messages: 2, Input: 5, Output: 45, CacheRead: 200, CacheWrite: 20}
	if got := res.Usage["sonnet"]; got != want {
		t.Errorf("usage %+v, want %+v", got, want)
	}
	st := f.state()
	w := st.Workers[res.Worker]
	for k, v := range map[string]string{"agent": "claude", "model": "sonnet", "effort": "medium", "keep-open": "true",
		"retry-request": "req-1", "spec-file": f.prompt, "task-title": "ENG-1 dev: implement", "worktree": "path:" + f.folder} {
		if w.Start[k] != v {
			t.Errorf("worker-start --%s %q, want %q", k, w.Start[k], v)
		}
	}
	if !st.EnvAtStart[0] {
		t.Error("the env of the agent was not in the folder when the worker started")
	}
	if _, err := os.Stat(filepath.Join(f.folder, ".claude", "settings.local.json")); !os.IsNotExist(err) {
		t.Errorf("the env of the agent is left in the folder: %v", err)
	}
}

func TestDeny(t *testing.T) {
	f := newFixture(t, []event{
		{Approval: &fakeApproval{Tool: "Bash", Detail: "mkdir /tmp/x"}},
		{Done: "succeeded", Body: "Skipped the mkdir."},
	})
	s := f.step("req-1")
	s.DenyReason = "Not for this role."
	res := f.run(s)
	if res.Status != runner.Done || !slices.Equal(res.Denied, []string{"Bash: mkdir /tmp/x"}) {
		t.Errorf("got %+v", res)
	}
	if got := f.state().Denied; !slices.Equal(got, []string{"Not for this role."}) {
		t.Errorf("deny reasons %q", got)
	}
}

func TestWaiting(t *testing.T) {
	f := newFixture(t, []event{{Approval: &fakeApproval{Tool: "ExitPlanMode", NoDeny: true}}})
	res := f.run(f.step("req-1"))
	if res.Status != runner.Waiting {
		t.Errorf("got %+v", res)
	}
	if w := f.state().Workers[res.Worker]; w.Liveness != "live" {
		t.Errorf("a waiting worker is kept: %+v", w)
	}
}

func TestExited(t *testing.T) {
	f := newFixture(t, []event{{Exit: true}})
	res := f.run(f.step("req-1"))
	if res.Status != runner.Interrupted || !strings.Contains(res.Summary, "exited") {
		t.Errorf("got %+v", res)
	}
}

func TestFailed(t *testing.T) {
	f := newFixture(t, []event{{Done: "failed", Body: "No access to the repo."}})
	if res := f.run(f.step("req-1")); res.Status != runner.Failed || res.Summary != "No access to the repo." {
		t.Errorf("got %+v", res)
	}
}

// TestQuestion answers ask, which no one reads, with the way to ask a
// person.
func TestQuestion(t *testing.T) {
	f := newFixture(t, []event{{Question: "Which word?"}, {Done: "succeeded", Body: "Picked one."}})
	if res := f.run(f.step("req-1")); res.Status != runner.Done {
		t.Errorf("got %+v", res)
	}
	if got := f.state().Replies; len(got) != 1 || !strings.Contains(got[0], "needs_input") {
		t.Errorf("replies %q", got)
	}
}

func TestTimeout(t *testing.T) {
	f := newFixture(t, []event{})
	s := f.step("req-1")
	s.Timeout = 300 * time.Millisecond
	res := f.run(s)
	if res.Status != runner.Interrupted || !strings.Contains(res.Summary, "no report within") {
		t.Errorf("got %+v", res)
	}
	if w := f.state().Workers[res.Worker]; w.State != "stopped" {
		t.Errorf("the worker of a step out of time is stopped: %+v", w)
	}
}

// TestCancel runs the fake as a process, as orca runs, since a cancel kills
// the orca that waits.
func TestCancel(t *testing.T) {
	f := newFixture(t, []event{})
	f.r.Exec, f.r.Bin, f.r.Env = nil, os.Args[0], append(os.Environ(), "FAKE_ORCA_DIR="+f.dir)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Cancel once the worker runs.
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if len(f.state().Order) > 0 {
				break
			}
		}
		cancel()
	}()
	_, err := f.do(ctx, f.step("req-1"))
	if err != context.Canceled {
		t.Fatalf("got %v", err)
	}
	st := f.state()
	if w := st.Workers[st.Order[0]]; w.State != "stopped" {
		t.Errorf("a cancel stops the worker: %+v", w)
	}
}

// TestAgain calls Run again with the same request, as after the process
// that waited died: the same worker goes on, and a report that was taken
// before is read from the inbox.
func TestAgain(t *testing.T) {
	f := newFixture(t, []event{{Silent: "succeeded", Body: "Finished while no one waited."}})
	first := f.run(f.step("req-1"))
	again := f.run(f.step("req-1"))
	for _, res := range []ended{first, again} {
		if res.Status != runner.Done || res.Summary != "Finished while no one waited." {
			t.Errorf("got %+v", res)
		}
	}
	if st := f.state(); st.Starts != 1 || again.Worker != first.Worker {
		t.Errorf("%d workers started, workers %s and %s", st.Starts, first.Worker, again.Worker)
	}
}

// TestEarlierWorker stops a worker in the same folder whose request is
// not the one of the step, so that a folder has one worker.
func TestEarlierWorker(t *testing.T) {
	f := newFixture(t, []event{}, []event{{Done: "succeeded", Body: "ok"}})
	s := f.step("req-1")
	s.Timeout = 100 * time.Millisecond
	first := f.run(s)
	// The first worker is stopped once its step runs out of time; make it
	// live again, as one whose waiter died would be.
	orcatest.Edit(f.dir, func(st *orcatest.State) {
		st.Workers[first.Worker].State, st.Workers[first.Worker].Liveness = "ready", "live"
	})
	res := f.run(f.step("req-2"))
	if res.Status != runner.Done {
		t.Errorf("got %+v", res)
	}
	if w := f.state().Workers[first.Worker]; w.State != "stopped" {
		t.Errorf("the earlier worker runs on: %+v", w)
	}
}

func TestFollowUp(t *testing.T) {
	f := newFixture(t, []event{{Done: "succeeded", Body: "Need a decision."}}, []event{{Done: "succeeded", Body: "Went on with blue."}})
	first := f.run(f.step("req-1"))
	s := f.step("req-2")
	s.FollowUp = &runner.FollowUp{Worker: first.Worker, Subject: "Answer", Body: "Use blue."}
	res := f.run(s)
	if res.Status != runner.Done || res.Summary != "Went on with blue." || res.Worker == first.Worker {
		t.Errorf("got %+v", res)
	}
	if w := f.state().Workers[res.Worker]; w.Start["body"] != "Use blue." || w.Start["to"] != "dispatch:"+first.Worker {
		t.Errorf("follow-up %+v", w.Start)
	}
}

// TestFollowUpOfNone starts another worker when the one that was kept open
// is gone, and the same one when the step is started again.
func TestFollowUpOfNone(t *testing.T) {
	f := newFixture(t, []event{{Done: "succeeded", Body: "Need a decision."}}, []event{{Done: "succeeded", Body: "Began anew."}})
	first := f.run(f.step("req-1"))
	orcatest.Edit(f.dir, func(st *orcatest.State) { st.Workers[first.Worker].Gone = true })
	s := f.step("req-2")
	s.FollowUp = &runner.FollowUp{Worker: first.Worker, Subject: "Answer", Body: "Use blue."}
	res, again := f.run(s), f.run(s)
	if res.Status != runner.Done || res.Summary != "Began anew." || res.Worker == first.Worker || again.Worker != res.Worker {
		t.Errorf("got %+v, %+v", res, again)
	}
	st := f.state()
	if w := st.Workers[res.Worker]; w.Start["spec-file"] != f.prompt || st.Starts != 2 || !st.Workers[first.Worker].Released {
		t.Errorf("%d workers, the last with %+v", st.Starts, w.Start)
	}
	// One that Orca does not answer for is not taken for gone.
	orcatest.Edit(f.dir, func(st *orcatest.State) { st.Down = true })
	if _, err := f.r.Start(context.Background(), s); !errors.Is(err, runner.ErrUnreachable) {
		t.Errorf("got %v", err)
	}
}

// TestUnreachable tells an Orca that does not run from a command that it
// refuses.
func TestUnreachable(t *testing.T) {
	f := newFixture(t)
	if err := f.r.Stop(context.Background(), "ctx_none"); err == nil || errors.Is(err, runner.ErrUnreachable) || !IsCode(err, "dispatch_not_found") {
		t.Errorf("got %v", err)
	}
	orcatest.Edit(f.dir, func(st *orcatest.State) { st.Down = true })
	if _, err := f.r.Wait(context.Background(), f.step("req-1"), "ctx_1"); !errors.Is(err, runner.ErrUnreachable) {
		t.Errorf("got %v", err)
	}
}

// TestEnvThroughLinks writes the env of the agent in the folder only, also
// where the agent put links.
func TestEnvThroughLinks(t *testing.T) {
	f := newFixture(t, []event{{Done: "succeeded"}})
	outside := t.TempDir()
	s := f.step("req-1")
	s.Agent.Env = map[string]string{"TOKEN": "secret"}
	claude := filepath.Join(f.folder, ".claude")
	if err := os.Symlink(outside, claude); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Start(context.Background(), s); err == nil {
		t.Error("the env went where the link leads")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("wrote %v", entries)
	}
	if err := os.WriteFile(filepath.Join(outside, "settings.local.json"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.End(context.Background(), s, time.Now()); err == nil {
		t.Error("the file of a person was removed")
	}
	if _, err := os.Stat(filepath.Join(outside, "settings.local.json")); err != nil {
		t.Error(err)
	}
	// A link in place of the file goes, and what it leads to stays.
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(f.folder, "note")
	if err := os.WriteFile(note, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../note", filepath.Join(claude, "settings.local.json")); err != nil {
		t.Fatal(err)
	}
	f.run(s)
	if b, _ := os.ReadFile(note); string(b) != "mine" {
		t.Errorf("note %s", b)
	}
}

func TestCoordinator(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h := f.r.Coordinator
	if got, err := f.r.EnsureCoordinator(ctx, filepath.Dir(f.folder)); err != nil || got != h {
		t.Errorf("a live coordinator is kept: %s %v", got, err)
	}
	orcatest.Edit(f.dir, func(st *orcatest.State) { st.Terminals[h] = false })
	got, err := f.r.EnsureCoordinator(ctx, filepath.Dir(f.folder))
	if err != nil || got == h {
		t.Fatalf("a closed coordinator is replaced: %s %v", got, err)
	}
	// The Run is coordinated by the closed terminal: the next check takes
	// it back for the new one.
	f.script([]event{{Done: "succeeded", Body: "ok"}})
	if res := f.run(f.step("req-x")); res.Status != runner.Done {
		t.Errorf("got %+v", res)
	}
	if !strings.Contains(f.log.String(), "taking the Run") {
		t.Errorf("log:\n%s", f.log.String())
	}
}

// TestRelease closes what a worker that ended kept open, and stops one
// that still runs.
func TestRelease(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, []event{{Done: "succeeded"}}, nil)
	res := f.run(f.step("req-1"))
	for range 2 {
		if err := f.r.Release(ctx, res.Worker); err != nil {
			t.Fatal(err)
		}
	}
	if w := f.state().Workers[res.Worker]; !w.Released || w.State != "succeeded" {
		t.Errorf("got %+v", w)
	}
	running, err := f.r.Start(ctx, f.step("req-2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.r.Release(ctx, running); err != nil {
		t.Fatal(err)
	}
	if w := f.state().Workers[running]; w.Released || w.State != "stopped" || w.Liveness != "exited" {
		t.Errorf("got %+v", w)
	}
	if err := f.r.Release(ctx, "ctx_none"); err == nil {
		t.Error("Release of no worker succeeded")
	}
}

func TestForget(t *testing.T) {
	f := newFixture(t, []event{{Done: "succeeded"}})
	f.run(f.step("req-1"))
	if _, found := f.state().Repos[f.folder]; !found {
		t.Fatal("the folder was not added to Orca")
	}
	if err := f.r.Forget(context.Background(), f.folder); err != nil {
		t.Fatal(err)
	}
	if _, found := f.state().Repos[f.folder]; found {
		t.Error("Forget left the folder in Orca")
	}
	if err := f.r.Forget(context.Background(), f.folder); err != nil {
		t.Errorf("Forget of a folder that is gone: %v", err)
	}
}

func TestEnvOfCodex(t *testing.T) {
	f := newFixture(t, []event{{Done: "succeeded"}})
	s := f.step("req-1")
	s.Agent = runner.Agent{Kind: "codex", Model: "gpt-codex", Effort: "medium", Env: map[string]string{"A": "b"}}
	if _, err := f.r.Start(context.Background(), s); err == nil || !strings.Contains(err.Error(), "only claude") {
		t.Errorf("got %v", err)
	}
}

func TestCodexUsage(t *testing.T) {
	home := t.TempDir()
	folder := "/work/roles/reviewer"
	since := time.Now().Add(-time.Minute)
	at := func(d time.Duration) string { return since.Add(d).UTC().Format(time.RFC3339Nano) }
	lines := []string{
		`{"type":"session_meta","timestamp":"` + at(0) + `","payload":{"cwd":"` + folder + `"}}`,
		`{"type":"turn_context","timestamp":"` + at(time.Second) + `","payload":{"model":"gpt-codex"}}`,
		`{"type":"event_msg","timestamp":"` + at(-time.Hour) + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":999,"output_tokens":999}}}}`,
		`{"type":"event_msg","timestamp":"` + at(2*time.Second) + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":7}}}}`,
		`{"type":"event_msg","timestamp":"` + at(3*time.Second) + `","payload":{"type":"token_count","info":null}}`,
	}
	dir := filepath.Join(home, "sessions", "2026", "11", "29")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-1.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A session in another folder does not count.
	other := strings.Replace(strings.Join(lines, "\n"), folder, "/elsewhere", 1)
	if err := os.WriteFile(filepath.Join(dir, "rollout-2.jsonl"), []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	u, err := codexUsage(home, folder, since)
	if err != nil {
		t.Fatal(err)
	}
	if want := (runner.Tokens{Messages: 1, Input: 40, CacheRead: 60, Output: 7}); u["gpt-codex"] != want || len(u) != 1 {
		t.Errorf("got %+v", u)
	}
	if u, err := codexUsage(t.TempDir(), folder, since); err != nil || len(u) != 0 {
		t.Errorf("no sessions: %v %v", u, err)
	}
}
