// Package orcatest is a fake of the program orca for tests: it keeps its
// state in a folder, as Orca keeps it in its app, so each command may be a
// process of its own. A worker follows the events of a script, or runs a
// program that plays its agent.
package orcatest

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Event is one thing that a worker of a script does.
type Event struct {
	// Done reports with worker_done and this outcome.
	Done string `json:"done,omitempty"`
	Body string `json:"body,omitempty"`
	// Silent ends with this outcome, with a report that an earlier check
	// already took.
	Silent string `json:"silent,omitempty"`
	// Approval asks for permission and waits for an answer.
	Approval *Approval `json:"approval,omitempty"`
	// Question asks the coordinator and waits for a reply.
	Question string `json:"question,omitempty"`
	// Exit ends the process without a report.
	Exit bool `json:"exit,omitempty"`
	// Transcript writes the messages of Claude Code in the folder.
	Transcript []Message `json:"transcript,omitempty"`
}

// Approval is a prompt for permission.
type Approval struct {
	Tool   string `json:"tool"`
	Detail string `json:"detail"`
	// NoDeny leaves deny out of what the prompt allows.
	NoDeny bool `json:"no_deny,omitempty"`
}

// Message is a message of a transcript of Claude Code.
type Message struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Input  int64  `json:"input"`
	Output int64  `json:"output"`
	// Old dates the message an hour back, before the step.
	Old bool `json:"old,omitempty"`
}

// Worker is a worker.
type Worker struct {
	Dispatch, Task, Run, Folder, Title string
	State, Liveness                    string
	Events                             []Event
	// Blocked is the approval or question that the worker waits on, and
	// Refused that the last one was refused.
	Blocked  string
	Refused  bool
	Released bool
	// Gone is a worker whose terminal was closed, which takes no follow-up.
	Gone bool
	// Start is what worker-start or send got.
	Start map[string]string
	// Pid is the process group of the program that plays its agent.
	Pid int
}

// Mail is a message in the mailbox of a Run.
type Mail struct {
	ID, Type, Subject, Body string
	Payload                 map[string]any
	Read                    bool
}

// State is what Orca keeps.
type State struct {
	Seq       int
	Repos     map[string]string // path → id
	Terminals map[string]bool   // handle → alive
	Runs      map[string]string // run → coordinator
	Requests  map[string]string // request → dispatch or run
	Workers   map[string]*Worker
	Order     []string // dispatches in the order they started
	Mail      map[string][]*Mail
	// Starts counts the workers that started, each with a script of its own.
	Starts  int
	Calls   [][]string
	Denied  []string
	Replies []string
	// EnvAtStart says whether the folder had the env of the agent when
	// each worker started.
	EnvAtStart []bool
	// Down is an app that does not run.
	Down bool
}

// Settled are the states of a worker whose Dispatch is over.
var Settled = []string{"succeeded", "failed", "stopped", "abandoned", "cancelled", "canceled"}

// Orca is a fake of the program, with its state in Dir.
type Orca struct {
	Dir string
	// Agent starts the program that plays the agent of a worker, and gives
	// its process group. Without it, a worker follows its script.
	Agent func(w Worker) (pid int, err error)
}

// Read reads the state.
func Read(dir string) *State {
	s := &State{Repos: map[string]string{}, Terminals: map[string]bool{}, Runs: map[string]string{},
		Requests: map[string]string{}, Workers: map[string]*Worker{}, Mail: map[string][]*Mail{}}
	if b, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			panic(err)
		}
	}
	return s
}

// Edit changes the state, which one process does at a time.
func Edit(dir string, fn func(s *State)) {
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		panic(err)
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		panic(err)
	}
	s := Read(dir)
	fn(s)
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	// A test reads the state while the fake runs: write it whole.
	tmp := filepath.Join(dir, "state.json.new")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "state.json")); err != nil {
		panic(err)
	}
}

// Script writes what the workers do, in the order they start.
func Script(dir string, workers ...[]Event) error {
	b, err := json.Marshal(workers)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "script.json"), b, 0o600)
}

func (s *State) next(prefix string) string {
	s.Seq++
	return fmt.Sprintf("%s_%d", prefix, s.Seq)
}

// command is a command line of orca.
type command struct {
	name  string
	flags map[string]string
}

func parse(args []string) command {
	c := command{flags: map[string]string{}}
	var words []string
	for i := 0; i < len(args); i++ {
		name, flag := strings.CutPrefix(args[i], "--")
		switch {
		case !flag:
			words = append(words, args[i])
		case slices.Contains([]string{"json", "wait", "keep-open", "full", "force", "no-deny"}, name):
			c.flags[name] = "true"
		case i+1 < len(args):
			i++
			c.flags[name] = args[i]
		}
	}
	c.name = strings.Join(words, " ")
	return c
}

// failure is a command that Orca refuses.
type failure struct{ code, msg string }

// Run answers one command as Orca does, and gives its exit code.
func (o Orca) Run(args []string, out io.Writer) int {
	c := parse(args)
	var deadline time.Time
	if c.name == "orchestration check" {
		ms, _ := strconv.Atoi(c.flags["timeout-ms"])
		deadline = time.Now().Add(time.Duration(ms) * time.Millisecond)
	}
	for first := true; ; first = false {
		var result any
		var fail *failure
		Edit(o.Dir, func(s *State) {
			if first {
				s.Calls = append(s.Calls, args)
			}
			result, fail = o.answer(s, c)
		})
		if fail != nil {
			b, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]string{"code": fail.code, "message": fail.msg}})
			_, _ = fmt.Fprintln(out, string(b))
			return 1
		}
		if m, ok := result.(map[string]any); ok && !deadline.IsZero() && m["messages"] == nil && time.Now().Before(deadline) {
			for !unread(Read(o.Dir), c.flags["run"]) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			continue
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "result": result})
		_, _ = fmt.Fprintln(out, string(b))
		return 0
	}
}

// unread reports whether the mailbox of a Run holds something new.
func unread(s *State, run string) bool {
	return slices.ContainsFunc(s.Mail[run], func(m *Mail) bool { return !m.Read })
}

func (o Orca) answer(s *State, c command) (any, *failure) {
	refuse := func(code, msg string) (any, *failure) { return nil, &failure{code, msg} }
	flags := c.flags
	if flags["json"] != "true" {
		return refuse("usage", "the runner always asks for --json")
	}
	if (flags["environment"] == "local") == (c.name == "account list") {
		return refuse("usage", "--environment local on every command but account list")
	}
	if s.Down {
		return refuse("runtime_unavailable", "Orca is not running")
	}
	switch c.name {
	case "account list":
		return map[string]any{"accounts": []any{}, "activeAccountId": "", "systemDefaultHome": filepath.Join(o.Dir, "claude")}, nil
	case "repo list":
		var repos []map[string]string
		for path, id := range s.Repos {
			repos = append(repos, map[string]string{"id": id, "path": path})
		}
		return map[string]any{"repos": repos}, nil
	case "repo add":
		s.Repos[flags["path"]] = s.next("repo")
		return map[string]any{"repo": map[string]string{"id": s.Repos[flags["path"]], "path": flags["path"]}}, nil
	case "project setups":
		var setups []map[string]string
		for path, id := range s.Repos {
			setups = append(setups, map[string]string{"id": id, "repoId": id, "path": path})
		}
		return map[string]any{"setups": setups}, nil
	case "project setup-delete":
		for path, id := range s.Repos {
			if id == flags["setup"] && flags["force"] == "true" {
				delete(s.Repos, path)
				return map[string]any{"deleted": id}, nil
			}
		}
		return refuse("not_found", "no setup "+flags["setup"])
	case "terminal create":
		if _, found := s.Repos[strings.TrimPrefix(flags["worktree"], "path:")]; !found {
			return refuse("worktree_not_found", "no project at "+flags["worktree"])
		}
		h := s.next("term")
		s.Terminals[h] = true
		return map[string]any{"terminal": map[string]any{"handle": h}}, nil
	case "terminal show":
		alive, found := s.Terminals[flags["terminal"]]
		if !found {
			return refuse("terminal_handle_stale", "terminal_handle_stale")
		}
		t := map[string]any{"handle": flags["terminal"], "connected": alive}
		if !alive {
			t["exitCause"] = map[string]string{"kind": "operator_close"}
		}
		return map[string]any{"terminal": t}, nil
	case "orchestration run-create":
		if !s.Terminals[flags["from"]] {
			return refuse("no_active_sender_terminal", "no terminal "+flags["from"])
		}
		if id, seen := s.Requests[flags["retry-request"]]; seen {
			return map[string]any{"runId": id}, nil
		}
		id := s.next("run")
		s.Runs[id] = flags["from"]
		s.Requests[flags["retry-request"]] = id
		return map[string]any{"runId": id, "objective": flags["objective"]}, nil
	case "orchestration run-use":
		s.Runs[flags["id"]] = flags["from"]
		return map[string]any{"runId": flags["id"]}, nil
	case "orchestration worker-start", "orchestration send":
		return o.start(s, c)
	case "orchestration worker-list":
		var rows []map[string]string
		for _, d := range s.Order {
			w := s.Workers[d]
			if w.Run == flags["run"] {
				rows = append(rows, map[string]string{"dispatchId": d, "state": w.State, "liveness": w.Liveness,
					"workspace": "repo::" + w.Folder})
			}
		}
		return map[string]any{"workers": rows}, nil
	case "orchestration check":
		if s.Runs[flags["run"]] != flags["terminal"] {
			return refuse("consumer_fenced", "this caller does not coordinate the run")
		}
		var msgs []map[string]any
		for _, m := range s.Mail[flags["run"]] {
			if !m.Read {
				m.Read = true
				msgs = append(msgs, map[string]any{"id": m.ID, "type": m.Type, "subject": m.Subject, "body": m.Body, "payload": m.Payload})
			}
		}
		if msgs == nil {
			return map[string]any{"messages": nil}, nil
		}
		return map[string]any{"messages": msgs}, nil
	case "orchestration inbox":
		var msgs []map[string]any
		for _, m := range s.Mail[flags["run"]] {
			p, _ := json.Marshal(m.Payload)
			msgs = append(msgs, map[string]any{"id": m.ID, "type": m.Type, "body": m.Body, "payload": string(p)})
		}
		return map[string]any{"messages": msgs}, nil
	case "orchestration reply":
		for _, w := range s.Workers {
			if w.Blocked == flags["id"] {
				s.Replies = append(s.Replies, flags["body"])
				w.Blocked = ""
				s.advance(o.Dir, w)
				return map[string]any{"id": s.next("msg")}, nil
			}
		}
		return refuse("dispatch_inactive", "the question is closed")
	}
	w := s.Workers[flags["dispatch"]]
	if w == nil {
		return refuse("dispatch_not_found", c.name+": no worker "+flags["dispatch"])
	}
	switch c.name {
	case "orchestration worker-show":
		return map[string]string{"dispatchId": w.Dispatch, "state": w.State, "liveness": w.Liveness, "workspace": "repo::" + w.Folder}, nil
	case "orchestration worker-stop":
		if !slices.Contains(Settled, w.State) {
			w.State = "stopped"
		}
		w.kill()
		w.Liveness, w.Events = "exited", nil
		return map[string]string{"dispatchId": w.Dispatch, "state": "stopped", "processAction": "closed_agent_terminal"}, nil
	case "orchestration worker-release":
		if !slices.Contains(Settled, w.State) {
			return refuse("dispatch_not_settled", "the worker still runs")
		}
		w.Released, w.Liveness = true, "exited"
		return map[string]string{"dispatchId": w.Dispatch, "state": "released"}, nil
	case "orchestration deny":
		if w.Blocked != flags["prompt"] || s.Runs[w.Run] != flags["from"] {
			return refuse("not_found", "no open approval "+flags["prompt"])
		}
		s.Denied = append(s.Denied, flags["reason"])
		s.mail(w, "status", "Worker approval answered", "Denied", map[string]any{"dispatchId": w.Dispatch})
		w.Blocked, w.Refused = "", true
		s.advance(o.Dir, w)
		return map[string]any{"approvalId": flags["prompt"], "denied": "Deny"}, nil
	}
	return refuse("unknown_command", c.name)
}

// start starts a worker, or one that goes on with a follow-up.
func (o Orca) start(s *State, c command) (any, *failure) {
	flags := c.flags
	if s.Runs[flags["run"]] != flags["from"] {
		return nil, &failure{"consumer_fenced", "this caller does not coordinate the run"}
	}
	if id, seen := s.Requests[flags["retry-request"]]; seen {
		return map[string]any{"dispatchId": id, "state": "ready", "mutation": map[string]any{"replayed": true}}, nil
	}
	folder, title := strings.TrimPrefix(flags["worktree"], "path:"), flags["task-title"]
	if c.name == "orchestration send" {
		prev := s.Workers[strings.TrimPrefix(flags["to"], "dispatch:")]
		switch {
		case prev == nil:
			return nil, &failure{"dispatch_not_found", "no worker " + flags["to"]}
		case prev.Gone || prev.Released:
			return nil, &failure{"terminal_gone", "the terminal of " + prev.Dispatch + " is closed"}
		}
		folder, title = prev.Folder, prev.Title
		b, _ := os.ReadFile(flags["body-file"])
		flags["body"] = string(b)
		flags["spec-file"] = prev.Start["spec-file"]
	} else if _, found := s.Repos[folder]; !found {
		return nil, &failure{"worktree_not_found", "no project at " + folder}
	}
	var scripts [][]Event
	if b, err := os.ReadFile(filepath.Join(o.Dir, "script.json")); err == nil {
		if err := json.Unmarshal(b, &scripts); err != nil {
			panic(err)
		}
	}
	w := &Worker{Dispatch: s.next("ctx"), Task: s.next("task"), Run: flags["run"], Folder: folder, Title: title,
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
	if o.Agent != nil {
		if w.Pid, err = o.Agent(*w); err != nil {
			return map[string]any{"dispatchId": w.Dispatch, "state": "failed", "failedStage": err.Error()}, nil
		}
	}
	s.advance(o.Dir, w)
	return map[string]any{"dispatchId": w.Dispatch, "taskId": w.Task, "runId": w.Run, "state": "ready"}, nil
}

// kill kills the program that plays the agent of the worker.
func (w *Worker) kill() {
	if w.Pid > 1 {
		_ = syscall.Kill(-w.Pid, syscall.SIGKILL)
	}
}

func (s *State) mail(w *Worker, typ, subject, body string, payload map[string]any) *Mail {
	m := &Mail{ID: s.next("msg"), Type: typ, Subject: subject, Body: body, Payload: payload}
	s.Mail[w.Run] = append(s.Mail[w.Run], m)
	return m
}

// Do makes a worker do one thing, and gives the id of what it waits on.
func (s *State) Do(dir string, w *Worker, e Event) string {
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
		w.Blocked, w.Refused = id, false
	case e.Question != "":
		w.Blocked = s.mail(w, "question", "Question", e.Question, p).ID
	case e.Exit:
		p["stopReason"] = "exited"
		s.mail(w, "escalation", "Worker exited", "", p)
		w.State, w.Liveness = "failed", "exited"
	case e.Transcript != nil:
		transcript(dir, w, e.Transcript)
	}
	return w.Blocked
}

// advance runs the script of the worker up to what it waits on.
func (s *State) advance(dir string, w *Worker) {
	for len(w.Events) > 0 && w.Blocked == "" {
		e := w.Events[0]
		w.Events = w.Events[1:]
		s.Do(dir, w, e)
	}
}

var notAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// transcript writes messages as Claude Code writes them, each twice, as
// streaming does.
func transcript(dir string, w *Worker, msgs []Message) {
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
