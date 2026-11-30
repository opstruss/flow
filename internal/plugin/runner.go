package plugin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/runner/orca"
	"github.com/opstruss/flow/internal/workspace"
)

// The tasks of the plugin runner, which runs one step of an agent with the
// runner of runner.kind.
func init() {
	tasks["runner"] = map[string]task{
		"coordinator": runnerCoordinator,
		"start":       runnerStart,
		"wait":        runnerWait,
		"end":         runnerEnd,
		"stop":        runnerStop,
		"release":     runnerRelease,
		"forget":      runnerForget,
	}
}

// orcaExec runs orca in place of the program, in tests.
var orcaExec func(ctx context.Context, args []string) (stdout, stderr []byte, err error)

// input decodes one input of the task into v; a missing one leaves v as
// it is.
func (c *Call) input(name string, v any) error {
	raw, ok := c.Inputs[name]
	if !ok || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("the input %s: %w", name, err)
	}
	return nil
}

// inputs decodes inputs of the task, each into what it maps to.
func (c *Call) inputs(m map[string]any) error {
	for name, v := range m {
		if err := c.input(name, v); err != nil {
			return err
		}
	}
	return nil
}

// orcaRunner is the runner of Orca for a call, with the coordinator and
// the Orca Run of the issue that its inputs name.
func (c *Call) orcaRunner() (*orca.Runner, *config.Config, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, nil, err
	}
	if cfg.Runner.Kind != "orca" {
		return nil, nil, fmt.Errorf("runner.kind %s has no runner in this version", cfg.Runner.Kind)
	}
	r := &orca.Runner{Log: c.Log, Exec: orcaExec}
	if r.Exec == nil {
		if _, err := exec.LookPath("orca"); err != nil {
			return nil, nil, errors.New("runner.kind orca needs the orca command of the Orca app in PATH")
		}
	}
	return r, cfg, c.inputs(map[string]any{"coordinator": &r.Coordinator, "orca_run": &r.RunID})
}

// cancellable is the context of a task that opstruss runs cancel stops,
// with SIGINT, or a timeout with SIGTERM.
func cancellable() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// runnerCoordinator gives the handle of the terminal of the coordinator,
// in the folder coordinator of work_dir: the one of the input handle while
// it lives, or a new one.
func runnerCoordinator(c *Call) error {
	r, cfg, err := c.orcaRunner()
	if err != nil {
		return err
	}
	var root string
	if err := c.inputs(map[string]any{"root": &root, "handle": &r.Coordinator}); err != nil {
		return err
	}
	work, err := workDir(cfg, root)
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	h, err := r.EnsureCoordinator(ctx, filepath.Join(work, "coordinator"))
	if err != nil {
		return err
	}
	return c.WriteOutputs(map[string]string{"handle": h})
}

// stepTask is what the tasks of one step of an agent get. While one runs,
// it holds the folder of the issue, so that what a killed daemon left
// there is killed first.
type stepTask struct {
	*orca.Runner
	cfg      *config.Config
	issue    string
	settings config.Resolved
	step     runner.Step
	unlock   func()
}

func (c *Call) stepTask(ctx context.Context) (stepTask, error) {
	var t stepTask
	var err error
	if t.Runner, t.cfg, err = c.orcaRunner(); err != nil {
		return t, err
	}
	var root string
	if err := c.inputs(map[string]any{"issue": &t.issue, "root": &root, "folder": &t.step.Folder, "title": &t.step.Title,
		"prompt": &t.step.Prompt, "request": &t.step.Request, "follow_up": &t.step.FollowUp, "settings": &t.settings}); err != nil {
		return t, err
	}
	work, err := workDir(t.cfg, root)
	if err != nil {
		return t, err
	}
	dirs := workspace.Dirs{Root: root, Work: work}
	if rel, err := filepath.Rel(dirs.IssueDir(t.issue), t.step.Folder); err != nil || !filepath.IsLocal(rel) {
		return t, fmt.Errorf("%s is not a folder of %s", t.step.Folder, t.issue)
	}
	t.step.Timeout = time.Duration(t.cfg.Limits.StepTimeout)
	t.step.Agent = runner.Agent{Kind: t.settings.Kind, Model: t.settings.Model, Effort: t.settings.Effort}
	t.unlock, err = dirs.Lock(ctx, t.issue, os.Getenv("OPSTRUSS_RUN"), c.Log)
	return t, err
}

// agentEnv are the variables of an agent, with the values of their secrets.
func (c *Call) agentEnv(cfg *config.Config, name string) (map[string]string, error) {
	a := cfg.Agents[name]
	if a == nil {
		return nil, fmt.Errorf("no agent %q", name)
	}
	credentials, err := c.credentials()
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for key, v := range a.Env {
		env[key] = v.Text
		if v.Secret == "" {
			continue
		}
		if env[key] = credentials[v.Secret]; env[key] == "" {
			return nil, fmt.Errorf("no secret %s in credentials of the unit flow in opstruss.yaml, which agents.%s.env.%s names", v.Secret, name, key)
		}
	}
	return env, nil
}

// runnerStart starts the worker of a step, or gives the one that its
// request started.
func runnerStart(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, err := c.stepTask(ctx)
	if err != nil {
		return err
	}
	defer t.unlock()
	var runRequest string
	if err := c.input("run_request", &runRequest); err != nil {
		return err
	}
	if t.step.Request == "" || runRequest == "" {
		return errors.New("runner.start needs request and run_request, which the caller writes down before it calls")
	}
	if t.step.Agent.Env, err = c.agentEnv(t.cfg, t.settings.Agent); err != nil {
		return err
	}
	if _, err := t.EnsureRun(ctx, t.issue, runRequest); err != nil {
		return err
	}
	worker, err := t.Start(ctx, t.step)
	if err != nil {
		return err
	}
	return c.WriteOutputs(map[string]string{"worker": worker, "orca_run": t.RunID})
}

// runnerWait waits for the worker of a step.
func runnerWait(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, err := c.stepTask(ctx)
	if err != nil {
		return err
	}
	defer t.unlock()
	var worker string
	if err := c.input("worker", &worker); err != nil || worker == "" {
		return errors.Join(err, errors.New("no worker"))
	}
	res, err := t.Wait(ctx, t.step, worker)
	if err != nil {
		return err
	}
	resetAt := ""
	if !res.ResetAt.IsZero() {
		resetAt = res.ResetAt.UTC().Format(time.RFC3339)
	}
	return c.WriteOutputs(map[string]any{"status": res.Status, "summary": res.Summary, "denied": append([]string{}, res.Denied...), "reset_at": resetAt})
}

// runnerEnd takes away what the agent had for the time of the step, and
// counts what it used.
func runnerEnd(c *Call) error {
	ctx, stop := cancellable()
	defer stop()
	t, err := c.stepTask(ctx)
	if err != nil {
		return err
	}
	defer t.unlock()
	var since time.Time
	if err := c.input("since", &since); err != nil {
		return err
	}
	usage, err := t.End(ctx, t.step, since)
	if err != nil {
		return err
	}
	return c.WriteOutputs(map[string]any{"usage": usage})
}

func runnerStop(c *Call) error {
	return workerTask(c, func(ctx context.Context, r *orca.Runner, w string) error { return r.Stop(ctx, w) })
}

func runnerRelease(c *Call) error {
	return workerTask(c, func(ctx context.Context, r *orca.Runner, w string) error { return r.Release(ctx, w) })
}

func workerTask(c *Call, fn func(context.Context, *orca.Runner, string) error) error {
	r, _, err := c.orcaRunner()
	if err != nil {
		return err
	}
	var w string
	if err := c.input("worker", &w); err != nil || w == "" {
		return errors.Join(err, errors.New("no worker"))
	}
	ctx, stop := cancellable()
	defer stop()
	return fn(ctx, r, w)
}

func runnerForget(c *Call) error {
	r, _, err := c.orcaRunner()
	if err != nil {
		return err
	}
	var folder string
	if err := c.input("folder", &folder); err != nil || folder == "" {
		return errors.Join(err, errors.New("no folder"))
	}
	ctx, stop := cancellable()
	defer stop()
	return r.Forget(ctx, folder)
}
