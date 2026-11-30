package orca

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain makes the test binary the fake orca when FAKE_ORCA_DIR is set:
// the runner under test runs it as its orca.
func TestMain(m *testing.M) {
	if dir := os.Getenv("FAKE_ORCA_DIR"); dir != "" {
		os.Exit(fakeOrca(dir, os.Args[1:], os.Stdout))
	}
	os.Exit(m.Run())
}

// event is one thing that a fake worker does, in the order of its script.
type event struct {
	// Done reports with worker_done and this outcome.
	Done string `json:"done,omitempty"`
	Body string `json:"body,omitempty"`
	// Silent ends with this outcome, with a report that an earlier check
	// already took.
	Silent string `json:"silent,omitempty"`
	// Approval asks for permission and waits for a deny.
	Approval *fakeApproval `json:"approval,omitempty"`
	// Question asks the coordinator and waits for a reply.
	Question string `json:"question,omitempty"`
	// Exit ends the process without a report.
	Exit bool `json:"exit,omitempty"`
	// Transcript writes the messages of Claude Code in the folder.
	Transcript []transcriptMessage `json:"transcript,omitempty"`
}

type fakeApproval struct {
	Tool   string `json:"tool"`
	Detail string `json:"detail"`
	// NoDeny leaves deny out of what the prompt allows.
	NoDeny bool `json:"no_deny,omitempty"`
}

type transcriptMessage struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Input  int64  `json:"input"`
	Output int64  `json:"output"`
	// Old dates the message an hour back, before the step.
	Old bool `json:"old,omitempty"`
}

type fakeWorker struct {
	Dispatch, Task, Run, Folder string
	State, Liveness             string
	Events                      []event
	// Blocked is the approval or question that the worker waits on.
	Blocked  string
	Released bool
	// Start is what worker-start or send got.
	Start map[string]string
}

type fakeMail struct {
	ID, Type, Subject, Body string
	Payload                 map[string]any
	Read                    bool
}

type fakeState struct {
	Seq       int
	Repos     map[string]string // path → id
	Terminals map[string]bool   // handle → alive
	Runs      map[string]string // run → coordinator
	Requests  map[string]string // request → dispatch or run
	Workers   map[string]*fakeWorker
	Order     []string // dispatches in the order they started
	Mail      map[string][]*fakeMail
	Starts    int
	Calls     [][]string
	Denied    []string
	Replies   []string
	// EnvAtStart says whether the folder had the env of the agent when
	// each worker started.
	EnvAtStart []bool
}

func loadFake(dir string) *fakeState {
	s := &fakeState{Repos: map[string]string{}, Terminals: map[string]bool{}, Runs: map[string]string{},
		Requests: map[string]string{}, Workers: map[string]*fakeWorker{}, Mail: map[string][]*fakeMail{}}
	if b, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			panic(err)
		}
	}
	return s
}

func (s *fakeState) save(dir string) {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	// A test reads the state while the fake runs: write it whole.
	tmp := filepath.Join(dir, fmt.Sprintf("state.%d.json", os.Getpid()))
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "state.json")); err != nil {
		panic(err)
	}
}

func (s *fakeState) next(prefix string) string {
	s.Seq++
	return fmt.Sprintf("%s_%d", prefix, s.Seq)
}

// fakeOrca answers one command as Orca does, and gives its exit code.
func fakeOrca(dir string, args []string, out io.Writer) int {
	s := loadFake(dir)
	defer s.save(dir)
	s.Calls = append(s.Calls, args)
	flags := map[string]string{}
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			words = append(words, a)
			continue
		}
		name := strings.TrimPrefix(a, "--")
		switch name {
		case "json", "wait", "keep-open", "full", "force":
			flags[name] = "true"
		default:
			i++
			flags[name] = args[i]
		}
	}
	cmd := strings.Join(words, " ")
	ok := func(v any) int {
		b, _ := json.Marshal(map[string]any{"ok": true, "result": v})
		_, _ = fmt.Fprintln(out, string(b))
		return 0
	}
	fail := func(code, msg string) int {
		b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]string{"code": code, "message": msg}})
		_, _ = fmt.Fprintln(out, string(b))
		return 1
	}
	if flags["json"] != "true" {
		return fail("usage", "the runner always asks for --json")
	}
	if (flags["environment"] == "local") == (cmd == "account list") {
		return fail("usage", "--environment local on every command but account list")
	}
	switch cmd {
	case "account list":
		return ok(map[string]any{"accounts": []any{}, "activeAccountId": "", "systemDefaultHome": filepath.Join(dir, "claude")})
	case "repo list":
		var repos []map[string]string
		for path, id := range s.Repos {
			repos = append(repos, map[string]string{"id": id, "path": path})
		}
		return ok(map[string]any{"repos": repos})
	case "repo add":
		s.Repos[flags["path"]] = s.next("repo")
		return ok(map[string]any{"repo": map[string]string{"id": s.Repos[flags["path"]], "path": flags["path"]}})
	case "project setups":
		var setups []map[string]string
		for path, id := range s.Repos {
			setups = append(setups, map[string]string{"id": id, "repoId": id, "path": path})
		}
		return ok(map[string]any{"setups": setups})
	case "project setup-delete":
		for path, id := range s.Repos {
			if id == flags["setup"] && flags["force"] == "true" {
				delete(s.Repos, path)
				return ok(map[string]any{"deleted": id})
			}
		}
		return fail("not_found", "no setup "+flags["setup"])
	case "terminal create":
		if _, found := s.Repos[strings.TrimPrefix(flags["worktree"], "path:")]; !found {
			return fail("worktree_not_found", "no project at "+flags["worktree"])
		}
		h := s.next("term")
		s.Terminals[h] = true
		return ok(map[string]any{"terminal": map[string]any{"handle": h}})
	case "terminal show":
		alive, found := s.Terminals[flags["terminal"]]
		if !found {
			return fail("terminal_handle_stale", "terminal_handle_stale")
		}
		t := map[string]any{"handle": flags["terminal"], "connected": alive}
		if !alive {
			t["exitCause"] = map[string]string{"kind": "operator_close"}
		}
		return ok(map[string]any{"terminal": t})
	case "orchestration run-create":
		if !s.Terminals[flags["from"]] {
			return fail("no_active_sender_terminal", "no terminal "+flags["from"])
		}
		if id, seen := s.Requests[flags["retry-request"]]; seen {
			return ok(map[string]any{"runId": id})
		}
		id := s.next("run")
		s.Runs[id] = flags["from"]
		s.Requests[flags["retry-request"]] = id
		return ok(map[string]any{"runId": id, "objective": flags["objective"]})
	case "orchestration run-use":
		s.Runs[flags["id"]] = flags["from"]
		return ok(map[string]any{"runId": flags["id"]})
	case "orchestration worker-start", "orchestration send":
		if s.Runs[flags["run"]] != flags["from"] {
			return fail("consumer_fenced", "this caller does not coordinate the run")
		}
		if id, seen := s.Requests[flags["retry-request"]]; seen {
			return ok(map[string]any{"dispatchId": id, "state": "ready", "mutation": map[string]any{"replayed": true}})
		}
		folder := strings.TrimPrefix(flags["worktree"], "path:")
		if cmd == "orchestration send" {
			prev := s.Workers[strings.TrimPrefix(flags["to"], "dispatch:")]
			if prev == nil {
				return fail("not_found", "no worker "+flags["to"])
			}
			folder = prev.Folder
			b, _ := os.ReadFile(flags["body-file"])
			flags["body"] = string(b)
		} else if _, found := s.Repos[folder]; !found {
			return fail("worktree_not_found", "no project at "+folder)
		}
		var scripts [][]event
		if b, err := os.ReadFile(filepath.Join(dir, "script.json")); err == nil {
			if err := json.Unmarshal(b, &scripts); err != nil {
				panic(err)
			}
		}
		w := &fakeWorker{Dispatch: s.next("ctx"), Task: s.next("task"), Run: flags["run"], Folder: folder,
			State: "ready", Liveness: "live", Start: flags}
		if s.Starts < len(scripts) {
			w.Events = scripts[s.Starts]
		}
		s.Starts++
		_, err := os.Stat(filepath.Join(folder, ".claude", "settings.local.json"))
		s.EnvAtStart = append(s.EnvAtStart, err == nil)
		s.Workers[w.Dispatch] = w
		s.Order = append(s.Order, w.Dispatch)
		s.Requests[flags["retry-request"]] = w.Dispatch
		s.advance(dir, w)
		return ok(map[string]any{"dispatchId": w.Dispatch, "taskId": w.Task, "runId": w.Run, "state": "ready"})
	case "orchestration worker-list":
		var rows []map[string]string
		for _, d := range s.Order {
			w := s.Workers[d]
			if w.Run == flags["run"] {
				rows = append(rows, map[string]string{"dispatchId": d, "state": w.State, "liveness": w.Liveness,
					"workspace": "repo::" + w.Folder})
			}
		}
		return ok(map[string]any{"workers": rows})
	case "orchestration worker-show":
		w := s.Workers[flags["dispatch"]]
		if w == nil {
			return fail("not_found", "no worker")
		}
		return ok(map[string]string{"dispatchId": w.Dispatch, "state": w.State, "liveness": w.Liveness, "workspace": "repo::" + w.Folder})
	case "orchestration worker-stop":
		w := s.Workers[flags["dispatch"]]
		if w == nil {
			return fail("not_found", "no worker")
		}
		if !slices.Contains(settledStates, w.State) {
			w.State = "stopped"
		}
		w.Liveness, w.Events = "exited", nil
		return ok(map[string]string{"dispatchId": w.Dispatch, "state": "stopped", "processAction": "closed_agent_terminal"})
	case "orchestration worker-release":
		w := s.Workers[flags["dispatch"]]
		if w == nil {
			return fail("not_found", "no worker")
		}
		if !slices.Contains(settledStates, w.State) {
			return fail("dispatch_not_settled", "the worker still runs")
		}
		w.Released, w.Liveness = true, "exited"
		return ok(map[string]string{"dispatchId": w.Dispatch, "state": "released"})
	case "orchestration check":
		if s.Runs[flags["run"]] != flags["terminal"] {
			return fail("consumer_fenced", "this caller does not coordinate the run")
		}
		var msgs []map[string]any
		for _, m := range s.Mail[flags["run"]] {
			if !m.Read {
				m.Read = true
				msgs = append(msgs, map[string]any{"id": m.ID, "type": m.Type, "subject": m.Subject, "body": m.Body, "payload": m.Payload})
			}
		}
		if len(msgs) == 0 {
			ms, _ := strconv.Atoi(flags["timeout-ms"])
			time.Sleep(time.Duration(min(ms, 20)) * time.Millisecond)
		}
		return ok(map[string]any{"messages": msgs})
	case "orchestration inbox":
		var msgs []map[string]any
		for _, m := range s.Mail[flags["run"]] {
			p, _ := json.Marshal(m.Payload)
			msgs = append(msgs, map[string]any{"id": m.ID, "type": m.Type, "body": m.Body, "payload": string(p)})
		}
		return ok(map[string]any{"messages": msgs})
	case "orchestration deny":
		w := s.Workers[flags["dispatch"]]
		if w == nil || w.Blocked != flags["prompt"] || s.Runs[w.Run] != flags["from"] {
			return fail("not_found", "no open approval "+flags["prompt"])
		}
		s.Denied = append(s.Denied, flags["reason"])
		s.mail(w, "status", "Worker approval answered", "Denied", map[string]any{"dispatchId": w.Dispatch})
		w.Blocked = ""
		s.advance(dir, w)
		return ok(map[string]any{"approvalId": flags["prompt"], "denied": "Deny"})
	case "orchestration reply":
		for _, w := range s.Workers {
			if w.Blocked == flags["id"] {
				s.Replies = append(s.Replies, flags["body"])
				w.Blocked = ""
				s.advance(dir, w)
				return ok(map[string]any{"id": s.next("msg")})
			}
		}
		return fail("dispatch_inactive", "the question is closed")
	}
	return fail("unknown_command", cmd)
}

func (s *fakeState) mail(w *fakeWorker, typ, subject, body string, payload map[string]any) *fakeMail {
	m := &fakeMail{ID: s.next("msg"), Type: typ, Subject: subject, Body: body, Payload: payload}
	s.Mail[w.Run] = append(s.Mail[w.Run], m)
	return m
}

// advance runs the script of the worker up to what it waits on.
func (s *fakeState) advance(dir string, w *fakeWorker) {
	for len(w.Events) > 0 && w.Blocked == "" {
		e := w.Events[0]
		w.Events = w.Events[1:]
		p := map[string]any{"dispatchId": w.Dispatch, "taskId": w.Task}
		switch {
		case e.Done != "":
			p["outcome"] = e.Done
			s.mail(w, "worker_done", "done", e.Body, p)
			w.State = e.Done
		case e.Silent != "":
			p["outcome"] = e.Silent
			s.mail(w, "worker_done", "done", e.Body, p).Read = true
			w.State = e.Silent
		case e.Approval != nil:
			id := s.next("apr")
			allowed := []string{"allow", "deny"}
			if e.Approval.NoDeny {
				allowed = []string{"allow"}
			}
			p["stopReason"] = "needs-input"
			p["approval"] = map[string]any{"approvalId": id, "state": "open", "allowedActions": allowed,
				"summary": map[string]any{"title": "Allow " + e.Approval.Tool + "?", "tool": e.Approval.Tool, "detail": e.Approval.Detail}}
			s.mail(w, "escalation", "Worker is waiting for permission", "", p)
			w.Blocked = id
		case e.Question != "":
			w.Blocked = s.mail(w, "question", "Question", e.Question, p).ID
		case e.Exit:
			p["stopReason"] = "exited"
			s.mail(w, "escalation", "Worker exited", "", p)
			w.State, w.Liveness = "failed", "exited"
		case e.Transcript != nil:
			writeTranscript(dir, w, e.Transcript)
		}
	}
}

// writeTranscript writes messages as Claude Code writes them, each twice,
// as streaming does.
func writeTranscript(dir string, w *fakeWorker, msgs []transcriptMessage) {
	p := filepath.Join(dir, "claude", "projects", notAlnum.ReplaceAllString(w.Folder, "-"), w.Dispatch+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		panic(err)
	}
	var b strings.Builder
	for _, m := range msgs {
		at := time.Now()
		if m.Old {
			at = at.Add(-time.Hour)
		}
		for range 2 {
			line, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": at.UTC().Format(time.RFC3339Nano),
				"message": map[string]any{"id": m.ID, "model": m.Model, "usage": map[string]int64{
					"input_tokens": m.Input, "output_tokens": m.Output, "cache_read_input_tokens": 100, "cache_creation_input_tokens": 10}}})
			b.Write(line)
			b.WriteByte('\n')
		}
		b.WriteString(`{"type":"user","message":{"content":"hi"}}` + "\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		panic(err)
	}
}
