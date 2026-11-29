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
	"runtime"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/runner"
	"github.com/opstruss/flow/internal/runner/orca"
)

// The tasks of the plugin runner, which runs one step of an agent with the
// runner of runner.kind.
func init() {
	tasks["runner"] = map[string]task{
		"coordinator": runnerCoordinator,
		"run":         runnerRun,
		"stop":        runnerStop,
		"release":     runnerRelease,
		"forget":      runnerForget,
	}
}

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

// orcaRunner is the runner of Orca for a call, with the coordinator and
// the Orca Run of the issue that its inputs name.
func (c *Call) orcaRunner() (*orca.Runner, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	if cfg.Runner.Kind != "orca" {
		return nil, fmt.Errorf("runner.kind %s has no runner in this version", cfg.Runner.Kind)
	}
	if _, err := exec.LookPath("orca"); err != nil {
		return nil, errors.New("runner.kind orca needs the orca command of the Orca app in PATH")
	}
	r := &orca.Runner{Log: c.Log}
	if err := c.input("coordinator", &r.Coordinator); err != nil {
		return nil, err
	}
	if err := c.input("orca_run", &r.RunID); err != nil {
		return nil, err
	}
	return r, nil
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
	r, err := c.orcaRunner()
	if err != nil {
		return err
	}
	cfg, _ := c.Config()
	var root string
	if err := c.input("root", &root); err != nil {
		return err
	}
	work, err := cfg.WorkDir(root, os.Getenv("OPSTRUSS_PROJECT"), runtime.GOOS)
	if err != nil {
		return err
	}
	if err := c.input("handle", &r.Coordinator); err != nil {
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

// runnerRun runs one step and waits for it.
func runnerRun(c *Call) error {
	r, err := c.orcaRunner()
	if err != nil {
		return err
	}
	cfg, _ := c.Config()
	var in struct {
		Issue, Title, Folder, Prompt, Request, RunRequest, DenyReason string
		Agent                                                         runner.Agent
		FollowUp                                                      *runner.FollowUp
	}
	for name, v := range map[string]any{"issue": &in.Issue, "title": &in.Title, "folder": &in.Folder,
		"prompt": &in.Prompt, "request": &in.Request, "run_request": &in.RunRequest, "deny_reason": &in.DenyReason,
		"agent": &in.Agent, "follow_up": &in.FollowUp} {
		if err := c.input(name, v); err != nil {
			return err
		}
	}
	if in.Request == "" || in.RunRequest == "" {
		return errors.New("runner.run needs request and run_request, which the caller writes down before it calls")
	}
	ctx, stop := cancellable()
	defer stop()
	if _, err := r.EnsureRun(ctx, in.Issue, in.RunRequest); err != nil {
		return err
	}
	res, err := r.Run(ctx, runner.Step{Title: in.Title, Folder: in.Folder, Prompt: in.Prompt, Agent: in.Agent,
		Timeout: time.Duration(cfg.Limits.StepTimeout), Request: in.Request, FollowUp: in.FollowUp, DenyReason: in.DenyReason})
	if err != nil {
		return err
	}
	return c.WriteOutputs(map[string]any{"status": res.Status, "worker": res.Worker, "summary": res.Summary,
		"usage": res.Usage, "denied": append([]string{}, res.Denied...), "orca_run": r.RunID})
}

func runnerStop(c *Call) error {
	return workerTask(c, func(ctx context.Context, r *orca.Runner, w string) error { return r.Stop(ctx, w) })
}

func runnerRelease(c *Call) error {
	return workerTask(c, func(ctx context.Context, r *orca.Runner, w string) error { return r.Release(ctx, w) })
}

func workerTask(c *Call, fn func(context.Context, *orca.Runner, string) error) error {
	r, err := c.orcaRunner()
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
	r, err := c.orcaRunner()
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
