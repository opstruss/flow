// Package fake is a runner for tests of what runs steps: each step calls a
// function that plays the agent, which may write in the folder of the role
// as an agent would, and gives the end of the step.
package fake

import (
	"context"
	"fmt"
	"sync"

	"github.com/opstruss/flow/internal/runner"
)

// Runner runs each step with Agent, and keeps what it was asked.
type Runner struct {
	// Agent plays the agent of a step. Without it, every step is done.
	Agent func(s runner.Step) runner.Result

	mu        sync.Mutex
	steps     []runner.Step
	stopped   []string
	released  []string
	forgotten []string
}

var _ runner.Runner = (*Runner)(nil)

// Run runs the step with Agent; a step without a worker in its result
// gets one.
func (r *Runner) Run(ctx context.Context, s runner.Step) (runner.Result, error) {
	if err := ctx.Err(); err != nil {
		return runner.Result{}, err
	}
	r.mu.Lock()
	r.steps = append(r.steps, s)
	n := len(r.steps)
	r.mu.Unlock()
	res := runner.Result{Status: runner.Done}
	if r.Agent != nil {
		res = r.Agent(s)
	}
	if res.Worker == "" {
		res.Worker = fmt.Sprintf("fake-worker-%d", n)
	}
	if res.Usage == nil {
		res.Usage = runner.Usage{}
	}
	return res, nil
}

// Stop records the worker.
func (r *Runner) Stop(_ context.Context, worker string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = append(r.stopped, worker)
	return nil
}

// Release records the worker.
func (r *Runner) Release(_ context.Context, worker string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.released = append(r.released, worker)
	return nil
}

// Forget records the folder.
func (r *Runner) Forget(_ context.Context, folder string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forgotten = append(r.forgotten, folder)
	return nil
}

// Steps are the steps that Run got, in order.
func (r *Runner) Steps() []runner.Step {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]runner.Step(nil), r.steps...)
}

// Stopped, Released, and Forgotten are what the other calls got.
func (r *Runner) Stopped() []string   { return r.list(&r.stopped) }
func (r *Runner) Released() []string  { return r.list(&r.released) }
func (r *Runner) Forgotten() []string { return r.list(&r.forgotten) }

func (r *Runner) list(l *[]string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), (*l)...)
}
