// Package orca runs steps with Orca workers, through the orca command.
//
// Orca knows a caller by its terminal, so the workspace owns one terminal,
// the coordinator, whose handle every command names with --from. Each
// issue has an Orca Run of its own, which holds the mailbox of its
// workers: a check takes every message of a mailbox at once, so issues
// that shared one would take each other's reports.
package orca

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/childenv"
	"github.com/opstruss/flow/internal/runner"
)

// Runner runs steps of one issue with Orca workers.
type Runner struct {
	// Bin is the orca program; orca in PATH without it.
	Bin string
	// Env is the environment of orca; that of the process without it, less
	// what OpsTruss gives a task.
	Env []string
	// Coordinator is the handle of the terminal that is the identity of
	// the workspace in Orca, which EnsureCoordinator gives.
	Coordinator string
	// RunID is the Orca Run of the issue, which EnsureRun gives.
	RunID string
	// Poll is the longest wait of one check of the mailbox.
	Poll time.Duration
	// Log gets a line for each thing that the runner does.
	Log io.Writer
	// Exec runs orca in place of the program, for tests.
	Exec func(ctx context.Context, args []string) (stdout, stderr []byte, err error)
	// now is the clock, for tests.
	now func() time.Time
}

var _ runner.Runner = (*Runner)(nil)

// Error is a command that Orca refused, with its code.
type Error struct {
	Command string
	Code    string
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("orca %s: %s: %s", e.Command, e.Code, e.Message)
}

// Is makes errors.Is(err, runner.ErrUnreachable) true for a command that did
// not reach the runtime of Orca, as while the app is not running.
func (e *Error) Is(target error) bool {
	return target == runner.ErrUnreachable && strings.HasPrefix(e.Code, "runtime_")
}

// IsCode reports whether err is an Error with the code.
func IsCode(err error, code string) bool {
	var oe *Error
	return errors.As(err, &oe) && oe.Code == code
}

func (r *Runner) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *Runner) logf(format string, args ...any) {
	if r.Log != nil {
		_, _ = fmt.Fprintf(r.Log, format+"\n", args...)
	}
}

// call runs orca with the arguments and --json, and decodes the result of
// what it prints into out, which may be nil.
func (r *Runner) call(ctx context.Context, out any, args ...string) error {
	bin := r.Bin
	if bin == "" {
		bin = "orca"
	}
	var stdout, stderr bytes.Buffer
	var runErr error
	if r.Exec != nil {
		var o, e []byte
		o, e, runErr = r.Exec(ctx, append(args, "--json"))
		stdout.Write(o)
		stderr.Write(e)
	} else {
		cmd := exec.CommandContext(ctx, bin, append(args, "--json")...)
		if cmd.Env = r.Env; cmd.Env == nil {
			cmd.Env = childenv.Environ()
		}
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		runErr = cmd.Run()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	name := strings.Join(args[:min(2, len(args))], " ")
	var env struct {
		OK     bool           `json:"ok"`
		Result jsontext.Value `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	dec := jsontext.NewDecoder(&stdout)
	if err := json.UnmarshalDecode(dec, &env); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if runErr != nil && msg == "" {
			msg = runErr.Error()
		}
		return fmt.Errorf("orca %s printed no result: %s", name, msg)
	}
	if !env.OK {
		e := &Error{Command: name, Code: "unknown", Message: strings.TrimSpace(stderr.String())}
		if env.Error != nil {
			e.Code, e.Message = env.Error.Code, env.Error.Message
		}
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return fmt.Errorf("orca %s: %w", name, err)
	}
	return nil
}

// local pins a command to the Orca of this machine, whatever ORCA_* or a
// pairing code would select.
func local(args ...string) []string {
	return append(args[:2:2], append([]string{"--environment", "local"}, args[2:]...)...)
}

// EnsureCoordinator gives the handle of a live coordinator terminal, in the
// folder: the one of Coordinator while it lives, or a new one.
func (r *Runner) EnsureCoordinator(ctx context.Context, folder string) (string, error) {
	if r.Coordinator != "" {
		var show struct {
			Terminal struct {
				Connected bool `json:"connected"`
				ExitCause any  `json:"exitCause"`
			} `json:"terminal"`
		}
		err := r.call(ctx, &show, local("terminal", "show", "--terminal", r.Coordinator)...)
		var oe *Error
		if err != nil && !errors.As(err, &oe) {
			return "", err
		}
		if err == nil && show.Terminal.Connected && show.Terminal.ExitCause == nil {
			return r.Coordinator, nil
		}
		r.logf("the coordinator terminal %s is gone; opening another", r.Coordinator)
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	if err := r.ensureFolder(ctx, folder); err != nil {
		return "", err
	}
	var created struct {
		Terminal struct {
			Handle string `json:"handle"`
		} `json:"terminal"`
	}
	// The terminal only has to live: Orca knows the workspace by it.
	if err := r.call(ctx, &created, local("terminal", "create", "--worktree", "path:"+folder,
		"--title", "opstruss-flow coordinator", "--command", "exec sleep 2147483647")...); err != nil {
		return "", err
	}
	if created.Terminal.Handle == "" {
		return "", errors.New("orca terminal create gave no handle")
	}
	r.Coordinator = created.Terminal.Handle
	r.logf("opened the coordinator terminal %s", r.Coordinator)
	return r.Coordinator, nil
}

// EnsureRun gives the Orca Run of the issue: RunID when it is set, or a new
// one, made with the request id so that a call again gives the same Run.
func (r *Runner) EnsureRun(ctx context.Context, objective, request string) (string, error) {
	if r.RunID != "" {
		return r.RunID, nil
	}
	var res struct {
		RunID string `json:"runId"`
	}
	if err := r.call(ctx, &res, local("orchestration", "run-create", "--objective", objective,
		"--from", r.Coordinator, "--retry-request", request)...); err != nil {
		return "", err
	}
	if res.RunID == "" {
		return "", errors.New("orca orchestration run-create gave no run")
	}
	r.RunID = res.RunID
	return r.RunID, nil
}

// ensureFolder adds the folder to Orca as a project folder, unless it is
// one already.
func (r *Runner) ensureFolder(ctx context.Context, folder string) error {
	var list struct {
		Repos []struct {
			Path string `json:"path"`
		} `json:"repos"`
	}
	if err := r.call(ctx, &list, local("repo", "list")...); err != nil {
		return err
	}
	for _, repo := range list.Repos {
		if samePath(repo.Path, folder) {
			return nil
		}
	}
	return r.call(ctx, nil, local("repo", "add", "--path", folder, "--kind", "folder")...)
}

func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// workspacePath is the folder of a workspace of Orca, written as
// <repo id>::<path>.
func workspacePath(ws string) string {
	if _, path, ok := strings.Cut(ws, "::"); ok {
		return path
	}
	return ws
}

type worker struct {
	DispatchID string `json:"dispatchId"`
	State      string `json:"state"`
	Liveness   string `json:"liveness"`
	Workspace  string `json:"workspace"`
}

// settledStates are the states of a worker whose Dispatch is over.
var settledStates = []string{"succeeded", "failed", "stopped", "abandoned", "cancelled", "canceled"}

func (w worker) settled() bool { return slices.Contains(settledStates, w.State) }

// workers lists the workers of the Run of the issue.
func (r *Runner) workers(ctx context.Context) ([]worker, error) {
	var res struct {
		Workers []worker `json:"workers"`
	}
	err := r.call(ctx, &res, local("orchestration", "worker-list", "--run", r.RunID, "--limit", "100")...)
	return res.Workers, err
}

func (r *Runner) show(ctx context.Context, dispatch string) (worker, error) {
	var w worker
	err := r.call(ctx, &w, local("orchestration", "worker-show", "--dispatch", dispatch)...)
	return w, err
}

// Start starts the worker of a step; see runner.Runner.
func (r *Runner) Start(ctx context.Context, s runner.Step) (string, error) {
	if r.Coordinator == "" || r.RunID == "" {
		return "", errors.New("the runner has no coordinator or Run: EnsureCoordinator and EnsureRun come first")
	}
	if err := writeEnv(s.Folder, s.Agent); err != nil {
		return "", err
	}
	id, err := r.begin(ctx, s)
	if err != nil && ctx.Err() != nil {
		r.stopStarted(s)
	}
	return id, err
}

// Wait waits for the worker of a step; see runner.Runner.
func (r *Runner) Wait(ctx context.Context, s runner.Step, worker string) (runner.Result, error) {
	if r.Coordinator == "" || r.RunID == "" {
		return runner.Result{}, errors.New("the runner has no coordinator or Run: EnsureCoordinator and EnsureRun come first")
	}
	var res runner.Result
	err := r.wait(ctx, s, worker, &res)
	if ctx.Err() != nil {
		// A cancel stops the worker, wherever the step was.
		r.stopQuietly(worker)
		return res, ctx.Err()
	}
	return res, err
}

// End takes the variables of the agent away, and counts what it used; see
// runner.Runner.
func (r *Runner) End(ctx context.Context, s runner.Step, since time.Time) (runner.Usage, error) {
	err := removeEnv(s.Folder)
	return r.usage(ctx, s.Folder, s.Agent.Kind, since), err
}

// stopStarted stops the worker of a step whose start was cancelled before
// Orca answered: the start with the same request gives the worker that it
// made, or makes one, which is stopped at once.
func (r *Runner) stopStarted(s runner.Step) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id, err := r.begin(ctx, s)
	if err != nil {
		r.logf("could not find the worker of a cancelled start: %v", err)
		return
	}
	r.stopQuietly(id)
}

// started is what Orca says of a worker that it started, or that it sent a
// follow-up to.
type started struct {
	DispatchID  string `json:"dispatchId"`
	State       string `json:"state"`
	FailedStage string `json:"failedStage"`
}

// begin starts the worker of the step, goes on with the one that its
// request started, or sends a follow-up to a worker kept open, and gives
// the id of the worker.
func (r *Runner) begin(ctx context.Context, s runner.Step) (string, error) {
	if f := s.FollowUp; f != nil {
		id, err := r.followUp(ctx, s)
		var oe *Error
		if err == nil || !errors.As(err, &oe) || errors.Is(err, runner.ErrUnreachable) {
			return id, err
		}
		// The worker that was kept open is gone. A request is for one
		// command, so the start has one of its own.
		r.logf("%s takes no follow-up: %v; starting another worker", f.Worker, err)
		if err := r.Release(ctx, f.Worker); err != nil {
			r.logf("could not release %s: %v", f.Worker, err)
		}
		s.Request = secondRequest(s.Request)
	}
	before, err := r.workers(ctx)
	if err != nil {
		return "", err
	}
	if err := r.ensureFolder(ctx, s.Folder); err != nil {
		return "", err
	}
	var res started
	args := local("orchestration", "worker-start", "--run", r.RunID, "--from", r.Coordinator,
		"--retry-request", s.Request, "--spec-file", s.Prompt, "--task-title", s.Title,
		"--worktree", "path:"+s.Folder, "--agent", s.Agent.Kind, "--model", s.Agent.Model,
		"--effort", s.Agent.Effort, "--keep-open")
	if err := r.inRun(ctx, &res, args...); err != nil {
		return "", err
	}
	switch {
	case res.State == "failed" || res.State == "outcome_unknown":
		return "", fmt.Errorf("orca orchestration worker-start: the worker did not start (%s at %s)", res.State, res.FailedStage)
	case res.DispatchID == "":
		return "", errors.New("orca orchestration worker-start gave no worker")
	}
	// One worker for each folder of a role: one that a request whose
	// receipt is gone started is stopped.
	for _, w := range before {
		if w.DispatchID != res.DispatchID && samePath(workspacePath(w.Workspace), s.Folder) &&
			!w.settled() && w.Liveness != "exited" {
			r.logf("stopping %s, an earlier worker in the same folder", w.DispatchID)
			if err := r.Stop(ctx, w.DispatchID); err != nil {
				r.logf("could not stop %s: %v", w.DispatchID, err)
			}
		}
	}
	r.logf("worker %s runs %q in %s", res.DispatchID, s.Title, s.Folder)
	return res.DispatchID, nil
}

// followUp sends the follow-up of the step to the worker that was kept
// open, and gives the id of the worker that goes on with it.
func (r *Runner) followUp(ctx context.Context, s runner.Step) (string, error) {
	f := s.FollowUp
	body, err := os.CreateTemp("", "opstruss-flow-follow-up-*.md")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(body.Name()) }()
	_, err = body.WriteString(f.Body)
	if err := errors.Join(err, body.Close()); err != nil {
		return "", err
	}
	var res started
	if err := r.inRun(ctx, &res, local("orchestration", "send", "--to", "dispatch:"+f.Worker,
		"--subject", f.Subject, "--body-file", body.Name(), "--from", r.Coordinator, "--run", r.RunID,
		"--retry-request", s.Request)...); err != nil {
		return "", err
	}
	if res.DispatchID == "" {
		return "", errors.New("orca orchestration send gave no worker for the follow-up")
	}
	r.logf("sent a follow-up to %s: worker %s", f.Worker, res.DispatchID)
	return res.DispatchID, nil
}

// secondRequest is the id of a second request that a step makes of one: the
// same each time, so that a call again makes the same request.
func secondRequest(request string) string {
	b := sha256.Sum256([]byte("opstruss-flow second request\n" + request))
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// message is a message of the mailbox of a Run.
type message struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Subject string         `json:"subject"`
	Body    string         `json:"body"`
	Payload jsontext.Value `json:"payload"`
}

type payload struct {
	DispatchID string    `json:"dispatchId"`
	Outcome    string    `json:"outcome"`
	StopReason string    `json:"stopReason"`
	Approval   *approval `json:"approval"`
}

type approval struct {
	ID      string   `json:"approvalId"`
	State   string   `json:"state"`
	Allowed []string `json:"allowedActions"`
	Summary struct {
		Title  string `json:"title"`
		Tool   string `json:"tool"`
		Detail string `json:"detail"`
	} `json:"summary"`
}

// payload decodes the payload of a message, which the mailbox gives as an
// object and the inbox as a string that holds one.
func (m message) payload() payload {
	var p payload
	raw := []byte(m.Payload)
	var s string
	if json.Unmarshal(raw, &s) == nil {
		raw = []byte(s)
	}
	_ = json.Unmarshal(raw, &p)
	return p
}

// noAsk answers a worker that asked its coordinator, which no one reads.
const noAsk = "No one answers questions here. If a person must decide, write verdict needs_input " +
	"in result.json with the question in summary, and end; otherwise decide it yourself and say so in summary."

// wait waits for the worker until it ends, the step runs out of time, or
// ctx is cancelled, and says in res how it ended.
func (r *Runner) wait(ctx context.Context, s runner.Step, id string, res *runner.Result) error {
	deadline := r.clock().Add(s.Timeout)
	// A worker that ended while no one waited left its report in the
	// inbox, and the mailbox holds nothing more for it.
	if done, err := r.ended(ctx, id, res); done || err != nil {
		return err
	}
	poll := r.Poll
	if poll <= 0 {
		poll = 10 * time.Minute
	}
	for {
		left := deadline.Sub(r.clock())
		if left <= 0 {
			r.stopQuietly(id)
			res.Status = runner.Interrupted
			res.Summary = fmt.Sprintf("the worker gave no report within %s", s.Timeout)
			return nil
		}
		msgs, err := r.check(ctx, min(left, poll))
		if err != nil {
			return err
		}
		for _, m := range msgs {
			p := m.payload()
			if p.DispatchID != id {
				if p.DispatchID != "" {
					r.logf("mail %s for %s, an earlier worker, left", m.ID, p.DispatchID)
				}
				continue
			}
			switch m.Type {
			case "worker_done":
				res.Status = runner.Done
				if p.Outcome == "failed" {
					res.Status = runner.Failed
				}
				res.Summary = m.Body
				return nil
			case "escalation":
				a := p.Approval
				switch {
				case a != nil && a.State == "open" && slices.Contains(a.Allowed, "deny"):
					if err := r.deny(ctx, id, a, s.DenyReason); err != nil {
						return err
					}
					res.Denied = append(res.Denied, a.Summary.Tool+": "+a.Summary.Detail)
				case a != nil || p.StopReason == "needs-input":
					res.Status = runner.Waiting
					res.Summary = "the worker waits for a person in Orca: " + m.Subject
					return nil
				case p.StopReason == "lost":
					if w, err := r.show(ctx, id); err == nil && w.Liveness == "live" {
						r.logf("Orca lost track of %s, which still runs", id)
						continue
					}
					fallthrough
				default:
					res.Status = runner.Interrupted
					res.Summary = fmt.Sprintf("the worker stopped without a report (%s): %s", p.StopReason, m.Subject)
					return nil
				}
			case "question":
				if err := r.call(ctx, nil, local("orchestration", "reply", "--id", m.ID, "--body", noAsk,
					"--from", r.Coordinator, "--run", r.RunID)...); err != nil {
					r.logf("could not answer the question %s: %v", m.ID, err)
				}
			}
		}
	}
}

// ended reports whether the worker is over, and if so fills res from its
// state and its report in the inbox.
func (r *Runner) ended(ctx context.Context, id string, res *runner.Result) (bool, error) {
	w, err := r.show(ctx, id)
	if err != nil {
		return false, err
	}
	if !w.settled() {
		return false, nil
	}
	if w.State != "succeeded" && w.State != "failed" {
		res.Status = runner.Interrupted
		res.Summary = "the worker was " + w.State
		return true, nil
	}
	var inbox struct {
		Messages []message `json:"messages"`
	}
	if err := r.call(ctx, &inbox, local("orchestration", "inbox", "--run", r.RunID, "--limit", "200", "--full")...); err != nil {
		return false, err
	}
	for _, m := range inbox.Messages {
		if p := m.payload(); m.Type == "worker_done" && p.DispatchID == id {
			res.Status = runner.Done
			if p.Outcome == "failed" {
				res.Status = runner.Failed
			}
			res.Summary = m.Body
			return true, nil
		}
	}
	// Orca fails the Dispatch of a worker that exits without a report.
	res.Status = runner.Interrupted
	res.Summary = "the worker exited without a report"
	if w.State != "failed" {
		res.Summary = "the worker was " + w.State + " without a report"
	}
	return true, nil
}

// inRun runs a command of the Run of the issue. When another coordinator
// terminal holds the Run, as after Orca restarted and the runner opened
// another, it takes the Run back and runs the command again.
func (r *Runner) inRun(ctx context.Context, out any, args ...string) error {
	err := r.call(ctx, out, args...)
	if !IsCode(err, "consumer_fenced") {
		return err
	}
	r.logf("taking the Run %s back for %s", r.RunID, r.Coordinator)
	if err := r.call(ctx, nil, local("orchestration", "run-use", "--id", r.RunID, "--from", r.Coordinator)...); err != nil {
		return err
	}
	return r.call(ctx, out, args...)
}

// check waits up to d for mail of the Run, and takes it.
func (r *Runner) check(ctx context.Context, d time.Duration) ([]message, error) {
	var res struct {
		Messages []message `json:"messages"`
	}
	args := local("orchestration", "check", "--run", r.RunID, "--terminal", r.Coordinator, "--wait",
		"--types", "worker_done,escalation,question", "--timeout-ms", fmt.Sprint(max(d.Milliseconds(), 1)))
	err := r.inRun(ctx, &res, args...)
	var oe *Error
	if errors.As(err, &oe) && strings.Contains(oe.Code, "timeout") {
		return nil, nil
	}
	return res.Messages, err
}

// deny refuses a prompt for permission, so that the worker goes on.
func (r *Runner) deny(ctx context.Context, dispatch string, a *approval, reason string) error {
	if reason == "" {
		reason = "This role may not do that here. Go on without it, and say in result.json what you could not do."
	}
	r.logf("denied %s: %s", a.Summary.Tool, a.Summary.Detail)
	return r.call(ctx, nil, local("orchestration", "deny", "--dispatch", dispatch, "--prompt", a.ID,
		"--reason", reason, "--from", r.Coordinator)...)
}

// stopQuietly stops a worker after the context of the step ended.
func (r *Runner) stopQuietly(dispatch string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.Stop(ctx, dispatch); err != nil {
		r.logf("could not stop %s: %v", dispatch, err)
	}
}

// Stop stops a worker that still runs.
func (r *Runner) Stop(ctx context.Context, dispatch string) error {
	return r.call(ctx, nil, local("orchestration", "worker-stop", "--dispatch", dispatch)...)
}

// Release closes the terminal of a worker that ended, which keeps its
// transcript, and stops one that still runs, since Orca releases only what
// ended.
func (r *Runner) Release(ctx context.Context, dispatch string) error {
	w, err := r.show(ctx, dispatch)
	if err != nil {
		return err
	}
	if !w.settled() && w.Liveness != "exited" {
		return r.Stop(ctx, dispatch)
	}
	return r.call(ctx, nil, local("orchestration", "worker-release", "--dispatch", dispatch)...)
}

// Forget removes the folder of a role from the projects of Orca; worktree
// rm refuses the root of a project folder, and --force also drops what
// Orca keeps of a folder that was never opened.
func (r *Runner) Forget(ctx context.Context, folder string) error {
	var res struct {
		Setups []struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"setups"`
	}
	if err := r.call(ctx, &res, local("project", "setups")...); err != nil {
		return err
	}
	for _, s := range res.Setups {
		if samePath(s.Path, folder) {
			return r.call(ctx, nil, local("project", "setup-delete", "--setup", s.ID, "--force")...)
		}
	}
	return nil
}

// envFile is the file of the folder of a role that gives the agent its
// variables.
const envFile = ".claude/settings.local.json"

// writeEnv gives the agent its variables. A worker of Orca takes no
// environment, so they go in the config of the agent in the folder. The
// agent writes there as well, so no link of it is followed.
func writeEnv(folder string, a runner.Agent) error {
	if len(a.Env) == 0 {
		return nil
	}
	if a.Kind != "claude" {
		return fmt.Errorf("the env of an agent of kind %s does not reach an Orca worker yet; only claude takes it", a.Kind)
	}
	b, err := json.Marshal(map[string]any{"env": a.Env}, json.Deterministic(true))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(path.Dir(envFile), 0o755); err != nil {
		return err
	}
	if err := root.Remove(envFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(envFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

// removeEnv takes the variables away again, since they may hold secrets.
func removeEnv(folder string) error {
	root, err := os.OpenRoot(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(envFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
