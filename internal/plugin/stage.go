package plugin

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/childenv"
	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/workspace"
)

// The tasks of the plugin core that start and end a stage.
func init() {
	maps.Copy(tasks["core"], map[string]task{
		"begin":  coreBegin,
		"git":    coreGit,
		"folder": coreFolder,
		"finish": coreFinish,
	})
}

// stageTask is what a task of a stage gets.
type stageTask struct {
	cfg   *config.Config
	dirs  workspace.Dirs
	issue string
	stage *config.Stage
	claim core.Claim
	rec   core.Record
	// run is the run of the stage.
	run string
}

// stageTask reads the inputs of a task of a stage. Its claim is of the run
// that the task is in: another run of the issue has no business in it. A
// task that a workflow calls gets no stage, which is that of the claim.
func (c *Call) stageTask() (stageTask, error) {
	var t stageTask
	var err error
	if t.cfg, err = c.Config(); err != nil {
		return t, err
	}
	var stage string
	if err := c.inputs(map[string]any{"issue": &t.issue, "stage": &stage, "root": &t.dirs.Root, "claim": &t.claim, "record": &t.rec}); err != nil {
		return t, err
	}
	if stage == "" {
		stage = t.claim.Stage
	}
	if !core.IsIssueKey(t.issue) {
		return t, fmt.Errorf("%q is not the key of an issue", t.issue)
	}
	if t.dirs.Work, err = workDir(t.cfg, t.dirs.Root); err != nil {
		return t, err
	}
	if t.run = os.Getenv("OPSTRUSS_RUN"); t.run == "" {
		return t, errors.New("no $OPSTRUSS_RUN: opstruss runs this task")
	}
	switch {
	case t.claim.V != core.MemoryVersion || t.claim.Issue != t.issue:
		return t, fmt.Errorf("kv holds no claim of %s that this version reads", t.issue)
	case t.claim.Run != t.run:
		return t, fmt.Errorf("the claim of %s is of the run %q, and this is the run %s", t.issue, t.claim.Run, t.run)
	case t.claim.Stage != stage:
		return t, fmt.Errorf("the claim of %s is of the stage %s, and this is the stage %s", t.issue, t.claim.Stage, stage)
	}
	for _, s := range t.cfg.Stages {
		if s.Name == stage {
			t.stage = s
			return t, nil
		}
	}
	return t, fmt.Errorf("the stage %s is not in opstruss-flow.yaml", stage)
}

// role is the folder of the role of the stage.
func (t stageTask) role() workspace.Role {
	return workspace.Role{Dirs: t.dirs, Config: t.cfg, Issue: t.issue, Stage: t.stage, Attempt: t.claim.Attempt}
}

// raw is an input as it came, or null.
func (c *Call) raw(name string) jsontext.Value {
	if v := c.Inputs[name]; len(v) > 0 {
		return v
	}
	return jsontext.Value("null")
}

// coreBegin checks that a stage may begin: the issue is where its claim
// says, and the record of the issue takes the stage in.
func coreBegin(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var workflow string
	if err := c.input("workflow", &workflow); err != nil {
		return err
	}
	if workflow != t.claim.Workflow {
		return fmt.Errorf("the claim of %s is of the workflow %s, and this is %s", t.issue, t.claim.Workflow, workflow)
	}
	from, to := t.claim.State, ""
	switch {
	case from == t.stage.Queue:
		to = t.stage.Working
	case from != t.stage.Working:
		return fmt.Errorf("the claim of %s expects the state %s, which the stage %s neither takes issues from nor works in", t.issue, from, t.stage.Name)
	}
	step, err := c.working(t)
	if err != nil {
		return err
	}
	if step != "" {
		c.logf("a worker may be at the step %s; the worktrees and the folder stay as they are", step)
	}
	rec, role := t.rec, t.cfg.Roles[t.stage.Role]
	rec.V, rec.Issue, rec.Stage, rec.Blockers = core.MemoryVersion, t.issue, t.stage.Name, nil
	if t.rec.Attempts[t.stage.Name] != t.claim.Attempt {
		rec.Fixes = with(t.rec.Fixes, t.stage.Name, 0)
	}
	rec.Attempts = with(t.rec.Attempts, t.stage.Name, t.claim.Attempt)
	rec.Resumes = with(t.rec.Resumes, t.stage.Name, t.claim.Resumes)
	// The issue keeps who writes its code, and who reviews it.
	if ids := t.claim.Identities; role.Code == "write" {
		rec.Author = cmp.Or(rec.Author, ids.Author)
	} else {
		rec.Reviewer = cmp.Or(rec.Reviewer, ids.Reviewer)
	}
	waits := false
	for _, pub := range rec.Repos {
		waits = waits || pub.Pull > 0 && !pub.Merged
	}
	return c.WriteOutputs(map[string]any{
		"from": from, "to": to, "record": rec, "before": c.raw("record"), "working": step != "",
		"checks": waits && step == "" && slices.Contains(role.Gets, "checks"), "facts": t.facts("running"),
	})
}

// facts are what the status of the issue of a stage says.
func (t stageTask) facts(state string) map[string]string {
	s := t.claim.Settings
	return map[string]string{"state": state, "stage": stageFact(t.claim), "run": t.run, "pulls": strings.Join(t.rec.Pulls(), ", "),
		"agent": strings.TrimSpace(s.Agent + " " + s.Model + " " + s.Effort)}
}

// working is the step of the attempt that a worker may be at, or "".
func (c *Call) working(t stageTask) (string, error) {
	steps, err := c.steps(t.issue)
	if err != nil {
		return "", err
	}
	return core.Working(t.claim, steps), nil
}

// stageFact names a stage of an issue in its status.
func stageFact(cl core.Claim) string {
	if cl.Attempt > 1 {
		return fmt.Sprintf("%s, attempt %d", cl.Stage, cl.Attempt)
	}
	return cl.Stage
}

// with is a copy of counts with one of them set, or gone for 0.
func with(counts map[string]int, name string, n int) map[string]int {
	out := map[string]int{}
	maps.Copy(out, counts)
	out[name] = n
	if n == 0 {
		delete(out, name)
	}
	return out
}

// coreGit changes the refs or the worktrees of one clone, under its lock.
func coreGit(c *Call) error {
	cfg, err := c.Config()
	if err != nil {
		return err
	}
	var in struct {
		repo, op, issue, root, branch string
		rec                           core.Record
	}
	if err := c.inputs(map[string]any{"repo": &in.repo, "op": &in.op, "issue": &in.issue, "root": &in.root, "default_branch": &in.branch, "record": &in.rec}); err != nil {
		return err
	}
	switch {
	case cfg.Repos[in.repo] == nil:
		return fmt.Errorf("no repository %q", in.repo)
	case !core.IsIssueKey(in.issue):
		return fmt.Errorf("%q is not the key of an issue", in.issue)
	}
	work, err := workDir(cfg, in.root)
	if err != nil {
		return err
	}
	dirs := workspace.Dirs{Root: in.root, Work: work}
	ctx, stop := cancellable()
	defer stop()
	branch := in.rec.Repos[in.repo].Branch
	switch in.op {
	case "worktree":
		k, err := c.clone(ctx, cfg, dirs, in.repo, in.branch, cfg.IdentityFor("author", ""))
		if err != nil {
			return err
		}
		fresh, err := k.Sync(ctx, in.issue, branch)
		if err != nil {
			return err
		}
		if !fresh {
			c.logf("%s holds work of %s already; it stays as it is", in.repo, in.issue)
		}
		return c.WriteOutputs(gitPushed{})
	case "publish":
		return c.gitPublish(ctx, in.repo, in.branch)
	case "remove":
		if err := (workspace.Clone{Dirs: dirs, Config: cfg, Name: in.repo}).Remove(ctx, in.issue, branch); err != nil {
			return err
		}
		return c.WriteOutputs(gitPushed{})
	}
	return fmt.Errorf("%q is not a change of a clone that this version makes", in.op)
}

// gitPublish commits what a stage publishes of a repository, and pushes it.
func (c *Call) gitPublish(ctx context.Context, name, base string) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var p core.Publication
	if err := c.input("publication", &p); err != nil {
		return err
	}
	k, err := c.clone(ctx, t.cfg, t.dirs, name, base, t.author())
	if err != nil {
		return err
	}
	who, err := c.committer(t.cfg, t.author())
	if err != nil {
		return err
	}
	unlock, err := t.dirs.Lock(ctx, t.issue, t.run, c.Log)
	if err != nil {
		return err
	}
	defer unlock()
	pushed, err := k.Publish(ctx, t.issue, p, who, c.checkOthers(ctx, t, name))
	if err != nil {
		return err
	}
	if pushed.Refused == "" {
		c.logf("%s is at %.12s", p.Branch, pushed.Head)
	}
	return c.WriteOutputs(gitPushed(pushed))
}

// coreFolder makes the folder of the role of a stage ready: its documents,
// skills, and settings, and for a role that writes code, the setup of the
// repositories in scope.
func coreFolder(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var a tracker.Applied
	if err := c.input("tracker", &a); err != nil {
		return err
	}
	tr, err := c.tracker(t.cfg, a)
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	unlock, err := t.dirs.Lock(ctx, t.issue, t.run, c.Log)
	if err != nil {
		return err
	}
	defer unlock()
	slot, err := t.dirs.Slot(t.issue)
	if err != nil {
		return err
	}
	step, err := c.working(t)
	if err != nil {
		return err
	}
	if step != "" {
		c.logf("a worker may be at the step %s; the folder stays as it is", step)
		return nil
	}
	role := t.cfg.Roles[t.stage.Role]
	docs := workspace.Documents{Since: t.rec.Since, Told: core.ToldOf(t.cfg, t.issue, t.rec)}
	if docs.Issue, err = tr.Read(ctx, t.issue); err != nil {
		return err
	}
	if slices.Contains(role.Gets, "board") {
		if docs.Board, err = tr.Board(ctx); err != nil {
			return err
		}
	}
	var rejected string
	if err := c.input("rejected", &rejected); err != nil {
		return err
	}
	if rejected != "" {
		c.logf("%s", rejected)
		docs.Decided = &workspace.Decided{Verdict: core.Fail, Summary: rejected}
	}
	if err := c.forgeDocs(ctx, t, role, &docs); err != nil {
		return err
	}
	if err := t.role().Prepare(docs); err != nil {
		return err
	}
	if role.Code != "write" {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(t.cfg.Repos)) {
		if len(t.rec.Scope) > 0 && !slices.Contains(t.rec.Scope, name) {
			continue
		}
		if err := c.setup(ctx, t, name, slot); err != nil {
			return err
		}
	}
	return nil
}

// setup runs the setup of a repository in its worktree, once for each
// issue, and again when setup or one of its setup_files changed.
func (c *Call) setup(ctx context.Context, t stageTask, name string, slot int) error {
	repo := t.cfg.Repos[name]
	if len(repo.Setup) == 0 {
		return nil
	}
	dir := t.dirs.RepoDir(t.issue, name)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q\n", repo.Setup)
	for _, f := range repo.SetupFiles {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		_, _ = fmt.Fprintf(h, "%s %x\n", f, sha256.Sum256(b))
	}
	digest := hex.EncodeToString(h.Sum(nil))
	done := filepath.Join(t.dirs.OwnDir(t.issue), "setup", name)
	if b, err := os.ReadFile(done); err == nil && string(b) == digest {
		return nil
	}
	c.logf("setup of %s: %s", name, strings.Join(repo.Setup, " "))
	if err := c.program(ctx, dir, slot, repo.Setup); err != nil {
		return fmt.Errorf("setup of %s: %w", name, err)
	}
	if err := os.MkdirAll(filepath.Dir(done), 0o755); err != nil {
		return err
	}
	return os.WriteFile(done, []byte(digest), 0o600)
}

// program runs a program of a repository in its worktree, with what it
// prints in the log. The end of what it printed is in the error.
func (c *Call) program(ctx context.Context, dir string, slot int, argv []string) error {
	out, err := c.output(ctx, dir, slot, "", argv)
	if err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, strings.TrimSpace(out))
	}
	return nil
}

// output runs a program of a repository in its worktree, and gives the end
// of what it prints, which is in the log as well.
func (c *Call) output(ctx context.Context, dir string, slot int, stdin string, argv []string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(childenv.Environ(), fmt.Sprintf("OPSTRUSS_FLOW_SLOT=%d", slot))
	cmd.Stdin = strings.NewReader(stdin)
	var tail tailBuffer
	cmd.Stdout = &tee{&tail, c}
	cmd.Stderr = cmd.Stdout
	// A cancel asks the program to end first, as OpsTruss does.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	return tail.String(), err
}

// tee writes to the log and to a buffer.
type tee struct {
	tail *tailBuffer
	c    *Call
}

func (t *tee) Write(p []byte) (int, error) {
	if t.c.Log != nil {
		_, _ = t.c.Log.Write(p)
	}
	return t.tail.Write(p)
}

// tailBuffer keeps the end of what is written.
type tailBuffer struct{ bytes.Buffer }

const tailMost = 2 << 10

func (b *tailBuffer) Write(p []byte) (int, error) {
	n, err := b.Buffer.Write(p)
	if over := b.Len() - tailMost; over > 0 {
		b.Next(over)
	}
	return n, err
}

// ending is why a task of a stage failed, which finish tells the issue.
type ending struct {
	Run string `json:"run"`
	// Task names the task for a person, or is "" when Reason does.
	Task   string `json:"task"`
	Reason string `json:"reason"`
	// Kind is the kind of the end of a step, or "" for a failure.
	Kind string `json:"kind,omitempty"`
}

func endingFile(dirs workspace.Dirs, issue string) string {
	return filepath.Join(dirs.OwnDir(issue), "end.json")
}

// stageTasks are the tasks whose failure ends a stage, by their plugins.
var stageTasks = map[string][]string{
	"core":   {"begin", "git", "folder", "builtin", "step", "step-end", "check", "tasks-left", "finish", "published"},
	"runner": {"coordinator", "start", "wait"},
	"forge":  {"checks", "pull", "review", "reply", "merge"},
}

// keepEnding keeps why a task of a stage failed. It is of use only: that it
// cannot is no other failure.
func (c *Call) keepEnding(failed error) {
	if failed == nil || !slices.Contains(stageTasks[c.Plugin], c.Task) {
		return
	}
	cfg, err := c.Config()
	if err != nil {
		return
	}
	var issue, root string
	if c.inputs(map[string]any{"issue": &issue, "root": &root}) != nil || !core.IsIssueKey(issue) {
		return
	}
	work, err := workDir(cfg, root)
	if err != nil {
		return
	}
	e := ending{Run: os.Getenv("OPSTRUSS_RUN"), Task: c.Task, Reason: failed.Error()}
	if c.Plugin == "runner" || c.Plugin == "forge" || c.Task == "step" || c.Task == "step-end" {
		// Its errors say what it is.
		e.Task = ""
	}
	var waits *waitingError
	switch {
	case errors.Is(failed, runner.ErrUnreachable):
		e.Kind = core.EndPaused
	case errors.As(failed, &waits):
		e.Kind = core.EndWaiting
	}
	_ = writeEnding(workspace.Dirs{Root: root, Work: work}, issue, e)
}

// writeEnding keeps why a stage ends.
func writeEnding(dirs workspace.Dirs, issue string, e ending) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dirs.OwnDir(issue), 0o755); err != nil {
		return err
	}
	return os.WriteFile(endingFile(dirs, issue), b, 0o600)
}

// ending reads why a stage ends, when a task of its run kept that.
func (t stageTask) ending() (e ending, ok bool) { return endingOf(t.dirs, t.issue, t.run) }

// endingOf reads why a run of a stage of an issue ended, when a task of it
// kept that.
func endingOf(dirs workspace.Dirs, issue, run string) (e ending, ok bool) {
	b, err := os.ReadFile(endingFile(dirs, issue))
	return e, err == nil && json.Unmarshal(b, &e) == nil && e.Run == run
}

// text says it to a person.
func (e ending) text() string {
	if e.Task == "" {
		return e.Reason
	}
	return e.Task + ": " + e.Reason
}

// steps are the steps of an issue, from the input steps.
func (c *Call) steps(issue string) ([]core.Step, error) {
	var kv map[string]jsontext.Value
	if err := c.input("steps", &kv); err != nil {
		return nil, err
	}
	return core.ReadSteps(kv, issue)
}

// The ends of a stage, for the component.
const (
	// endLeave leaves the claim to dispatch.
	endLeave = "leave"
	endStop  = "stop"
	endMove  = "move"
	// endAgain leaves the claim to dispatch as well, with a step that goes on.
	endAgain = "again"
)

// againStep is a step of a stage that goes on.
type againStep struct {
	Key    string         `json:"key"`
	Step   core.Step      `json:"step"`
	Before jsontext.Value `json:"before"`
	// Cut is why, for the claim.
	Cut string `json:"cut"`
}

// finished are the outputs of finish.
type finished struct {
	End string `json:"end"`
	// Stopped is the mark of a stop, in place of Mark.
	Stopped *core.Stopped  `json:"stopped"`
	Mark    jsontext.Value `json:"mark"`
	// Keep is true when the worker waits for an answer.
	Keep bool `json:"keep"`
	// From, To, Type, and Posts are for the move of the issue, and Record
	// what it keeps, in place of Before.
	From   string         `json:"from"`
	To     string         `json:"to"`
	Type   string         `json:"type"`
	Posts  []core.Post    `json:"posts"`
	Record *core.Record   `json:"record"`
	Before jsontext.Value `json:"before"`
	// Facts are for the status of the issue.
	Facts map[string]string `json:"facts"`
	// Publish is true when Work is published first, and Named is the record
	// of the issue with the names of it, in place of Before.
	Publish bool         `json:"publish"`
	Work    outgoing     `json:"work"`
	Named   *core.Record `json:"named"`
	// Again is the step that goes on, or null.
	Again *againStep `json:"again"`
}

// coreFinish decides where a stage leaves its issue: it checks what the
// stage left, and takes what it wrote.
func coreFinish(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var outcome string
	if err := c.input("outcome", &outcome); err != nil {
		return err
	}
	out := finished{End: endLeave, Mark: c.raw("stopped"), Before: c.raw("record"), Posts: []core.Post{},
		Work:  outgoing{Publications: map[string]core.Publication{}, Reviews: map[string]reviewing{}, Replies: []replying{}},
		Facts: map[string]string{"stage": stageFact(t.claim), "run": t.run, "pulls": strings.Join(t.rec.Pulls(), ", ")}}
	if outcome == "cancelled" {
		// Dispatch sees why: the issue moved, the daemon stopped, or a
		// person cancelled the run.
		c.logf("the run was cancelled; dispatch decides")
		return c.WriteOutputs(out)
	}
	steps, err := c.steps(t.issue)
	if err != nil {
		return err
	}
	tokens := core.TokensText(t.cfg, steps)
	out.Facts["tokens"] = tokens
	stop := func(reason string, keep bool) error {
		c.logf("%s stops: %s", t.issue, reason)
		out.End, out.Keep = endStop, keep
		out.Stopped = &core.Stopped{V: core.MemoryVersion, Issue: t.issue, Stage: t.stage.Name, Reason: reason, Run: t.run, Tokens: tokens, At: time.Now().UTC()}
		if keep {
			out.Stopped.Worker = t.claim.Worker
		}
		return c.WriteOutputs(out)
	}
	ctx, cancel := cancellable()
	defer cancel()
	if outcome != "success" {
		e, known := t.ending()
		if known && (e.Kind == core.EndCut || e.Kind == core.EndPaused) {
			c.logf("%s goes on by itself: %s", t.issue, e.Reason)
			return c.WriteOutputs(out)
		}
		// A stage whose issue a person moved is cancelled, and may fail for
		// that: there is nothing to tell the issue then.
		moved, err := c.moved(ctx, t)
		if err != nil {
			return err
		}
		if moved {
			c.logf("%s is not in %s any more; dispatch decides", t.issue, t.claim.State)
			return c.WriteOutputs(out)
		}
		if !known {
			return stop("a step of the workflow "+t.claim.Workflow+" failed; opstruss runs "+t.run+" shows which", false)
		}
		return stop(e.text(), e.Kind == core.EndWaiting)
	}
	unlock, err := t.dirs.Lock(ctx, t.issue, t.run, c.Log)
	if err != nil {
		return err
	}
	defer unlock()
	role := t.role()
	decided, err := role.Decided()
	if err != nil {
		return err
	}
	var res *core.Result
	if decided != nil {
		res = &core.Result{Verdict: decided.Verdict, Summary: decided.Summary}
	} else {
		res, err = t.result()
	}
	switch {
	case err != nil:
		return stop(err.Error(), false)
	case res == nil && !t.ran():
		return stop("the workflow "+t.claim.Workflow+" ran no step: run-stage in opstruss.yaml has no block for it", false)
	case res == nil:
		return stop("the stage "+t.stage.Name+" ended without specs/"+t.issue+"/"+core.ResultFile, false)
	}
	if err := role.Check(ctx); err != nil {
		return stop(err.Error(), false)
	}
	writes := t.cfg.Roles[t.stage.Role].Code == "write"
	// What a planner or a developer did not finish stays where it is.
	if decided == nil && (res.Verdict == core.Pass || !writes && t.stage.SettingsName() != "plan") {
		if _, err := role.Collect(); err != nil {
			return stop(err.Error(), false)
		}
	}
	o := proposal{record: t.rec}
	_, reviews := t.cfg.Roles[t.stage.Role].Can["review"]
	switch {
	case decided != nil:
	case writes && res.Verdict == core.Pass:
		o, err = c.change(ctx, t, res)
	case reviews && (res.Verdict == core.Pass || res.Verdict == core.Fail):
		o, err = c.reviews(ctx, t, res)
	}
	// What an agent has to put right, it gets back, with why.
	again := func(reason, cut string, counts bool) error {
		n := t.rec.Fixes[t.stage.Name]
		if counts && n >= t.cfg.Limits.PublishFixes {
			return stop(fmt.Sprintf("after %d times to put it right, which is limits.publish_fixes: %s", n, reason), false)
		}
		step, ok := core.Reopen(t.claim, steps, reason)
		if !ok {
			return stop(reason, false)
		}
		var kv map[string]jsontext.Value
		if err := c.input("steps", &kv); err != nil {
			return err
		}
		rec := t.rec
		if counts {
			rec.Fixes = with(t.rec.Fixes, t.stage.Name, n+1)
		}
		c.logf("%s goes on: %s", t.issue, reason)
		out.End, out.Record = endAgain, &rec
		out.Again = &againStep{Key: step.Key(), Step: step, Before: kv[step.Key()], Cut: cut}
		out.Facts["state"] = "runs again: " + cut
		return c.WriteOutputs(out)
	}
	switch {
	case err != nil:
		return err
	case o.stop != "":
		return stop(o.stop, false)
	case o.redo != "":
		return again(o.redo, o.redo, false)
	case len(o.problems) > 0:
		return again("What it left may not be published as it is:\n\n- "+strings.Join(o.problems, "\n- "), "what it left may not be published as it is", true)
	}
	j := core.Judge(t.cfg, t.claim, o.record, res, decided != nil && decided.Again || decided == nil && t.stage.Kind == "merge")
	if !o.empty() {
		out.Publish, out.Work, out.Named = true, o.outgoing, &o.record
		if out.Work.Publications == nil {
			out.Work.Publications = map[string]core.Publication{}
		}
		if out.Work.Reviews == nil {
			out.Work.Reviews = map[string]reviewing{}
		}
		if out.Work.Replies == nil {
			out.Work.Replies = []replying{}
		}
	}
	if j.Stop != "" {
		return stop(j.Stop, j.KeepWorker)
	}
	out.End, out.From, out.To, out.Type, out.Record = endMove, t.claim.State, j.To, j.Type, &j.Record
	out.Posts = append(out.Posts, j.Posts...)
	if t.stage.SettingsName() == "plan" && res.Verdict == core.Pass {
		docs := map[string]string{}
		for _, name := range config.Documents {
			if b, err := os.ReadFile(filepath.Join(t.dirs.SpecsDir(t.issue), name+".md")); err == nil {
				docs[name] = string(b)
			}
		}
		out.Posts = append(out.Posts, core.SpecPost(t.claim, docs))
	}
	out.Facts["state"] = fmt.Sprintf("%s, now in %s", res.Verdict, j.To)
	if names := outside(o.Publications, t.rec.Scope); len(names) > 0 {
		out.Facts["state"] += "; the plan did not name " + strings.Join(names, ", ") + ", which changed"
	}
	c.logf("%s goes to %s", t.issue, j.To)
	return c.WriteOutputs(out)
}

// outside are the repositories that changed, and are not in the scope of the
// plan.
func outside(changed map[string]core.Publication, scope []string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(changed)) {
		if len(scope) > 0 && !slices.Contains(scope, name) {
			names = append(names, name)
		}
	}
	return names
}

// moved reports whether the issue of a stage is elsewhere than its claim
// says.
func (c *Call) moved(ctx context.Context, t stageTask) (bool, error) {
	var a tracker.Applied
	if err := c.input("tracker", &a); err != nil {
		return false, err
	}
	tr, err := c.tracker(t.cfg, a)
	if err != nil {
		return false, err
	}
	is, err := tr.Read(ctx, t.issue)
	if err != nil {
		return false, err
	}
	return is.Outside || is.State != t.claim.State && (t.claim.Target == "" || is.State != t.claim.Target), nil
}

// result reads the result of the stage, or gives nil when there is none.
func (t stageTask) result() (*core.Result, error) {
	given, err := t.role().Given()
	if err != nil {
		return nil, err
	}
	b, err := t.role().Result()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return core.ParseResult(b, t.cfg, t.stage, given)
}

// markRan keeps that a step of a workflow ran in the run, so that a workflow
// that run-stage does not call is told from one without a result.
func (t stageTask) markRan() error {
	if err := os.MkdirAll(t.dirs.OwnDir(t.issue), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(t.dirs.OwnDir(t.issue), "ran"), []byte(t.run), 0o600)
}

func (t stageTask) ran() bool {
	b, err := os.ReadFile(filepath.Join(t.dirs.OwnDir(t.issue), "ran"))
	return err == nil && string(b) == t.run
}
