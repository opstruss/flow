// Package runner is the contract of a runner: it runs one step of an agent
// in the folder of a role, and says how the step ended and what it used.
// What the step means, and what it wrote, is for the caller to read in the
// folder; a runner only runs it.
package runner

import (
	"context"
	"errors"
	"time"
)

// Agent is the agent of a step, as the settings of the stage resolve it.
type Agent struct {
	// Kind is the id of the agent in the runner, as claude or codex.
	Kind   string `json:"kind"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Env holds the variables of agents.<name>.env, with each secret
	// resolved to its value.
	Env map[string]string `json:"env,omitempty"`
}

// Step is one step of an agent.
type Step struct {
	// Title names the step where the runner shows it, as
	// "ENG-12 dev: implement".
	Title string
	// Folder is the folder of the role, an absolute path.
	Folder string
	// Prompt is the file of the prompt of the step.
	Prompt string
	Agent  Agent
	// Timeout bounds the step: limits.step_timeout.
	Timeout time.Duration
	// Request is an id that the caller wrote down before the call, which
	// the runner gives each change it asks for. A call again with the same
	// Request goes on with the same worker rather than starting another.
	Request string
	// FollowUp answers a worker that was kept open after it asked for a
	// person, so that it goes on in the same session.
	FollowUp *FollowUp
	// DenyReason is what a worker is told when the runner refuses one of
	// its prompts for permission.
	DenyReason string
}

// FollowUp is a message to a worker that is kept open.
type FollowUp struct {
	Worker  string `json:"worker"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// Status is how a step ended.
type Status string

// The ends of a step.
const (
	// Done: the worker reported that it finished.
	Done Status = "done"
	// Failed: the worker reported that it could not finish.
	Failed Status = "failed"
	// Waiting: the worker waits for a person, on a prompt that the runner
	// cannot refuse. It is kept open.
	Waiting Status = "waiting"
	// Interrupted: the worker is gone or ran out of time without a report;
	// the step can go on with a new worker.
	Interrupted Status = "interrupted"
	// RateLimited: the provider of the agent refused for now; ResetAt says
	// until when, if it is known.
	RateLimited Status = "rate_limited"
)

// Tokens counts what the messages of one model used.
type Tokens struct {
	Messages   int64 `json:"messages"`
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Usage is what a step used, by model.
type Usage map[string]Tokens

// Add adds the tokens of u to the usage.
func (u Usage) Add(other Usage) {
	for m, t := range other {
		s := u[m]
		s.Messages += t.Messages
		s.Input += t.Input
		s.Output += t.Output
		s.CacheRead += t.CacheRead
		s.CacheWrite += t.CacheWrite
		u[m] = s
	}
}

// Result is how a step ended.
type Result struct {
	Status Status `json:"status"`
	// Summary is the report of the worker, or why the step ended without
	// one.
	Summary string    `json:"summary"`
	ResetAt time.Time `json:"reset_at,omitzero"`
	// Denied lists the prompts for permission that the runner refused, as
	// "<tool>: <what>".
	Denied []string `json:"denied,omitempty"`
}

// ErrUnreachable is the error of a call that did not reach the runner, as
// one that is not running: the same call may succeed later, and a worker
// may run meanwhile.
var ErrUnreachable = errors.New("the runner is not reached")

// Runner runs steps. Start, Wait, and End of one step may be calls of
// different processes, so what Start gives is all that the others need.
type Runner interface {
	// Start starts the worker of a step, or gives the one that a call with
	// the same Request started, and gives its id, which Wait, Stop, and
	// Release take. A cancel of ctx stops the worker.
	Start(ctx context.Context, s Step) (worker string, err error)
	// Wait waits until the worker of the step ends or Timeout passes. A
	// cancel of ctx stops the worker.
	Wait(ctx context.Context, s Step, worker string) (Result, error)
	// End takes away what Start put in the folder for the time of the
	// step, and counts what the agent used in the folder since then.
	End(ctx context.Context, s Step, since time.Time) (Usage, error)
	// Stop stops a worker that still runs.
	Stop(ctx context.Context, worker string) error
	// Release lets a worker go, with what it kept open; one that still
	// runs is stopped.
	Release(ctx context.Context, worker string) error
	// Forget lets the folder of a role go, once its issue is done.
	Forget(ctx context.Context, folder string) error
}
