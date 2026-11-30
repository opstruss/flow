package plugin

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/template"
	"github.com/opstruss/flow/internal/workspace"
)

// The tasks of the plugin core that a workflow is made of.
func init() {
	maps.Copy(tasks["core"], map[string]task{
		"builtin":    coreBuiltin,
		"step":       ofStep(coreStep),
		"step-end":   ofStep(coreStepEnd),
		"check":      coreCheck,
		"tasks-left": coreTasksLeft,
	})
}

// ofStep is a task of a step, whose errors name the step.
func ofStep(t task) task {
	return func(c *Call) error {
		err := t(c)
		var id string
		if err == nil || c.input("id", &id) != nil {
			return err
		}
		return fmt.Errorf("the step %s: %w", id, err)
	}
}

// block is a task that a workflow is made of. It holds the folder of the
// issue, and is kept to have run.
func (c *Call) block(ctx context.Context) (t stageTask, steps []core.Step, unlock func(), err error) {
	if t, err = c.stageTask(); err != nil {
		return t, nil, nil, err
	}
	if steps, err = c.steps(t.issue); err != nil {
		return t, nil, nil, err
	}
	if unlock, err = t.dirs.Lock(ctx, t.issue, t.run, c.Log); err != nil {
		return t, nil, nil, err
	}
	if err = t.markRan(); err != nil {
		unlock()
		return t, nil, nil, err
	}
	return t, steps, unlock, nil
}

// bases are the branches of the repositories, with the default branches
// that opstruss up read.
func (c *Call) bases(cfg *config.Config) (map[string]string, error) {
	var branches map[string]string
	err := c.input("branches", &branches)
	return workspace.Bases(cfg, branches), err
}

// coreBuiltin gives the steps of the built-in workflow of a stage.
func coreBuiltin(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, _, unlock, err := c.block(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	in, err := t.role().WorkflowInput(func(name string) bool { return template.HasPrompt(t.dirs.Root, name) })
	if err != nil {
		return err
	}
	w, err := core.BuiltIn(in)
	if err != nil {
		return err
	}
	when := ""
	if w.Merge {
		when = "for a conflict, "
	}
	for _, s := range w.Steps {
		c.logf("%sstep %s: %s", when, s.ID, cmp.Or(s.Skill, "the prompt "+s.Prompt))
	}
	return c.WriteOutputs(w)
}

// newRequest makes the id of a change that the runner is asked for: a UUID.
func newRequest() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// stepInput is a step as a workflow writes it.
type stepInput struct {
	ID, Skill, Prompt, Instructions, Role string
	Files                                 []string
	Result                                bool
}

func (c *Call) stepInput(t stageTask) (stepInput, error) {
	in := stepInput{Result: true}
	if err := c.inputs(map[string]any{"id": &in.ID, "skill": &in.Skill, "prompt": &in.Prompt, "instructions": &in.Instructions,
		"role": &in.Role, "files": &in.Files, "result": &in.Result}); err != nil {
		return in, err
	}
	switch {
	case !core.IsStepID(in.ID):
		return in, fmt.Errorf("%q is not an id of a step: lowercase letters, digits, - and _, from a letter", in.ID)
	case (in.Skill == "") == (in.Prompt == ""):
		return in, errors.New("a step needs a skill or a prompt, and not both")
	case in.Role != "" && in.Role != t.stage.Role:
		return in, fmt.Errorf("it has the role %s, and this version runs a step with the role of its stage only, %s", in.Role, t.stage.Role)
	}
	for _, f := range in.Files {
		if !filepath.IsLocal(f) {
			return in, fmt.Errorf("%q is not a file in specs/%s/", f, t.issue)
		}
	}
	return in, nil
}

// text is the prompt of a step, or what goes with its skill.
func (in stepInput) text(root string) (string, error) {
	if in.Prompt != "" {
		return template.Prompt(root, in.Prompt)
	}
	text, err := template.Prompt(root, in.Skill)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return text, err
}

// startInput is what the component gives to runner.start.
type startInput struct {
	Title    string           `json:"title"`
	Folder   string           `json:"folder"`
	Prompt   string           `json:"prompt"`
	Request  string           `json:"request"`
	FollowUp *runner.FollowUp `json:"follow_up"`
	Since    time.Time        `json:"since"`
}

// stepBegun are the outputs of step.
type stepBegun struct {
	// Run is true when an agent works on the step now.
	Run bool `json:"run"`
	// Key is the key of the step in kv, which holds Step in place of
	// Before.
	Key    string         `json:"key"`
	Step   *core.Step     `json:"step"`
	Before jsontext.Value `json:"before"`
	// Session is what the runner keeps the steps of the issue in, in place
	// of SessionBefore.
	Session       *core.Session     `json:"session"`
	SessionBefore jsontext.Value    `json:"session_before"`
	Start         *startInput       `json:"start"`
	Facts         map[string]string `json:"facts"`
}

// coreStep makes the folder of the role ready for a step, and says how its
// agent starts; a step that is done, or that comes after the stage ended,
// does nothing.
func coreStep(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, steps, unlock, err := c.block(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	in, err := c.stepInput(t)
	if err != nil {
		return err
	}
	role := t.role()
	p, err := core.PlanStep(t.claim, t.rec, steps, in.ID, role.Over(), time.Now().UTC(), newRequest)
	switch {
	case err != nil:
		return err
	case p.Waits != "":
		return &waitingError{p.Waits}
	}
	out := stepBegun{Before: jsontext.Value("null"), SessionBefore: c.raw("session"), Facts: map[string]string{}}
	if p.Skip != "" {
		c.logf("the step %s has nothing to do: %s", in.ID, p.Skip)
		return c.WriteOutputs(out)
	}
	var kv map[string]jsontext.Value
	if err := c.input("steps", &kv); err != nil {
		return err
	}
	out.Run, out.Key, out.Step = true, p.Step.Key(), &p.Step
	if v := kv[out.Key]; len(v) > 0 {
		out.Before = v
	}
	session, err := core.ReadSession(c.raw("session"), t.issue, newRequest)
	if err != nil {
		return err
	}
	out.Session = &session
	work := p.Step.Last()
	out.Start = &startInput{Title: fmt.Sprintf("%s %s: %s", t.issue, t.stage.Name, in.ID), Folder: role.Dir(),
		Prompt: role.Prompt(in.ID, len(p.Step.Work)), Request: work.Request, Since: work.Started}
	if p.Attach {
		c.logf("the step %s goes on with the worker of its request", in.ID)
	} else {
		if why := core.Limit(t.cfg, t.claim, t.rec, steps); why != "" {
			return errors.New(why)
		}
		if p.Step.Work[len(p.Step.Work)-1].LeftBefore, err = role.TasksLeft(); err != nil {
			return err
		}
		if err := c.beginStep(t, in, p.Step); err != nil {
			return err
		}
	}
	if worker := p.Follow(); worker != "" {
		earlier := p.Step.Work[len(p.Step.Work)-2]
		body, err := template.FollowUpMessage(template.FollowUp{Docs: "specs/" + t.issue, Paused: earlier.Status == core.StepPaused,
			Answers: role.Answers(), Result: in.Result})
		if err != nil {
			return err
		}
		out.Start.FollowUp = &runner.FollowUp{Worker: worker, Subject: "Go on with " + out.Start.Title, Body: body}
	}
	out.Facts = t.facts("running")
	out.Facts["step"], out.Facts["tokens"], out.Facts["ignored"] = in.ID, core.TokensText(t.cfg, steps), role.Ignored()
	return c.WriteOutputs(out)
}

// waitingError is a step whose worker waits for a person in the runner.
type waitingError struct{ what string }

func (e *waitingError) Error() string { return e.what }

// beginStep writes what the agent of a step reads.
func (c *Call) beginStep(t stageTask, in stepInput, step core.Step) error {
	text, err := in.text(t.dirs.Root)
	if err != nil {
		return err
	}
	bases, err := c.bases(t.cfg)
	if err != nil {
		return err
	}
	branches := map[string]string{}
	for name, pub := range t.rec.Repos {
		if pub.Head != "" && !pub.Merged {
			branches[name] = pub.Branch
		}
	}
	return t.role().Begin(workspace.Step{ID: in.ID, Skill: in.Skill, Kind: t.claim.Settings.Kind, Text: text, Instructions: in.Instructions,
		Files: in.Files, Result: in.Result, Scope: t.rec.Scope, Bases: bases, Branches: branches, Before: step.Work[:len(step.Work)-1]})
}

// stepEnded are the outputs of step-end.
type stepEnded struct {
	// Step is what kv holds of the step from here on.
	Step core.Step `json:"step"`
	// Reason is why the run of the stage ends here, or "".
	Reason string `json:"reason"`
	// Worker is the worker that the claim keeps, and Release the one to let
	// go, or "".
	Worker  string `json:"worker"`
	Release string `json:"release"`
	// Cut and Free are for the claim: why the stage goes on by itself, and
	// whether that counts as a resume.
	Cut  string `json:"cut"`
	Free bool   `json:"free"`
	// Agent is left alone for Pause, as 15m0s, or "".
	Agent string `json:"agent"`
	Pause string `json:"pause"`
	// Facts are for the status of an issue that waits, or null.
	Facts map[string]string `json:"facts"`
}

// coreStepEnd judges how a step ended: from the report of its worker, from
// what it left, and from what its role may not change.
func coreStepEnd(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, _, unlock, err := c.block(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	in, err := c.stepInput(t)
	if err != nil {
		return err
	}
	role := t.role()
	var step core.Step
	var resetAt string
	r := core.Report{Now: time.Now().UTC()}
	if err := c.inputs(map[string]any{"step": &step, "status": &r.Status, "summary": &r.Summary, "denied": &r.Denied,
		"reset_at": &resetAt, "worker": &r.Worker, "usage": &r.Usage}); err != nil {
		return err
	}
	if resetAt != "" {
		if r.ResetAt, err = time.Parse(time.RFC3339, resetAt); err != nil {
			return err
		}
	}
	if len(step.Work) == 0 || step.Key() != (core.Step{Issue: t.issue, Stage: t.claim.Stage, Attempt: t.claim.Attempt, ID: in.ID}).Key() {
		return fmt.Errorf("kv holds no work on the step %s that this version reads", in.ID)
	}
	e, known := t.ending()
	if r.Status == "" && known && e.Kind == core.EndPaused {
		r.Unreachable = e.Reason
	}
	if r.Left, err = role.TasksLeft(); err != nil {
		return err
	}
	if r.Status == runner.Done || r.Status == runner.Failed {
		r.Broken = role.Check(ctx)
		r.Result, r.Wrong = t.result()
		files := slices.Clone(in.Files)
		if in.Result {
			files = append(files, core.ResultFile)
		}
		if r.Missing, err = role.Missing(files); err != nil {
			return err
		}
		if r.Heads, err = role.Heads(ctx); err != nil {
			return err
		}
	}
	for _, d := range r.Denied {
		c.logf("refused: %s", d)
	}
	end := core.EndStep(step, r)
	out := stepEnded{Step: end.Step, Reason: end.Reason, Release: r.Worker}
	if end.Keep {
		out.Worker, out.Release = cmp.Or(r.Worker, t.claim.Worker), ""
	}
	switch end.Kind {
	case core.EndCut, core.EndPaused:
		out.Cut, out.Free = end.Reason, end.Kind == core.EndPaused
	}
	if end.Pause > 0 {
		out.Agent, out.Pause = t.claim.Settings.Agent, end.Pause.String()
		out.Facts = map[string]string{"state": "waits until " + r.Now.Add(end.Pause).Format("15:04 UTC") + ": " + end.Reason,
			"stage": stageFact(t.claim), "step": in.ID, "run": t.run}
	}
	if end.Reason != "" {
		c.logf("the step %s ended: %s", in.ID, end.Reason)
		if r.Status != "" {
			// Otherwise the task that failed kept why.
			if err := writeEnding(t.dirs, t.issue, ending{Run: t.run, Task: "the step " + in.ID, Reason: end.Reason, Kind: end.Kind}); err != nil {
				return err
			}
		}
	}
	return c.WriteOutputs(out)
}

// coreCheck runs the checks of each repository that the issue changed. One
// that fails makes the last step of an agent go on when the stage does.
func coreCheck(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, steps, unlock, err := c.block(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	out := struct {
		Reason string         `json:"reason"`
		Key    string         `json:"key"`
		Step   *core.Step     `json:"step"`
		Before jsontext.Value `json:"before"`
	}{Before: jsontext.Value("null")}
	if over := t.role().Over(); over != "" {
		c.logf("no checks: the stage ended with the verdict %s", over)
		return c.WriteOutputs(out)
	}
	if out.Reason, err = c.checks(ctx, t); err != nil {
		return err
	}
	if out.Reason == "" {
		return c.WriteOutputs(out)
	}
	if err := writeEnding(t.dirs, t.issue, ending{Run: t.run, Reason: out.Reason}); err != nil {
		return err
	}
	if s, ok := core.Reopen(t.claim, steps, "The checks of its work failed: "+out.Reason); ok {
		var kv map[string]jsontext.Value
		if err := c.input("steps", &kv); err != nil {
			return err
		}
		out.Key, out.Step, out.Before = s.Key(), &s, kv[s.Key()]
	}
	return c.WriteOutputs(out)
}

// checks runs the checks, and gives why one failed.
func (c *Call) checks(ctx context.Context, t stageTask) (failed string, err error) {
	bases, err := c.bases(t.cfg)
	if err != nil {
		return "", err
	}
	slot, err := t.dirs.Slot(t.issue)
	if err != nil {
		return "", err
	}
	checked := 0
	for _, name := range slices.Sorted(maps.Keys(t.cfg.Repos)) {
		dir, repo := t.dirs.RepoDir(t.issue, name), t.cfg.Repos[name]
		if bases[name] == "" {
			return "", fmt.Errorf("repos.%s has no base, and opstruss up has not read its default branch", name)
		}
		changed, err := git.Git{Dir: dir}.Changed(ctx, bases[name])
		if err != nil {
			return "", err
		}
		if !changed || len(repo.Check) == 0 {
			continue
		}
		// One out of the scope of the plan is not set up yet.
		if err := c.setup(ctx, t, name, slot); err != nil {
			return "", err
		}
		checked++
		c.logf("check of %s: %s", name, strings.Join(repo.Check, " "))
		if err := c.program(ctx, dir, slot, repo.Check); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return fmt.Sprintf("check of %s: %v", name, err), nil
		}
	}
	if checked == 0 {
		c.logf("no repository with a check changed")
	}
	return "", nil
}

// coreTasksLeft counts the tasks of tasks.md that are not done.
func coreTasksLeft(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, steps, unlock, err := c.block(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	left, err := t.role().TasksLeft()
	if err != nil {
		return err
	}
	return c.WriteOutputs(map[string]any{"left": left, "progress": core.Progress(t.claim, steps)})
}
