package core

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/runner"
)

// StepKey begins the keys of kv of steps.
const StepKey = "step-"

// StepStatus says where a step is.
type StepStatus string

// The states of a step.
const (
	// StepRunning: a worker may work on it. What a run that ended leaves so
	// was cut off with its daemon.
	StepRunning StepStatus = "running"
	// StepDone: it is over, and does not run again in its attempt.
	StepDone StepStatus = "done"
	// StepAsked: its worker is kept open for the answer of a person.
	StepAsked StepStatus = "asked"
	// StepWaiting: its worker waits for a person in the runner.
	StepWaiting StepStatus = "waiting"
	// StepPaused: the provider of its agent refused for now, and its worker
	// is kept open.
	StepPaused StepStatus = "paused"
	// StepCut: its worker ended without a report.
	StepCut StepStatus = "cut"
	// StepFailed: it ended, and not as it should.
	StepFailed StepStatus = "failed"
)

// Step is kv step-<issue>-<stage>-<attempt>-<id>: a step of an agent in an
// attempt of a stage.
type Step struct {
	V       int        `json:"v"`
	Issue   string     `json:"issue"`
	Stage   string     `json:"stage"`
	Attempt int        `json:"attempt"`
	ID      string     `json:"id"`
	Status  StepStatus `json:"status"`
	// Run is the run of OpsTruss that worked on it last.
	Run string `json:"run"`
	// Heads are the commits of the repositories when it was done.
	Heads map[string]string `json:"heads,omitempty"`
	// Work is the work of each worker on it, the last one last.
	Work []StepWork `json:"work"`
}

// StepWork is the work of one worker on a step.
type StepWork struct {
	// Request is the id of its start, and Follow the worker that was kept
	// open and goes on as this one, or "".
	Request string     `json:"request"`
	Follow  string     `json:"follow,omitempty"`
	Worker  string     `json:"worker,omitempty"`
	Started time.Time  `json:"started"`
	Ended   time.Time  `json:"ended,omitzero"`
	Status  StepStatus `json:"status"`
	// Reason is why the step was not done then, or what it asked.
	Reason string       `json:"reason,omitempty"`
	Usage  runner.Usage `json:"usage,omitempty"`
	// Denied are the prompts for permission that were refused.
	Denied []string `json:"denied,omitempty"`
	// LeftBefore and LeftAfter are how many tasks of tasks.md were not done
	// when it started, and when it ended.
	LeftBefore int `json:"left_before"`
	LeftAfter  int `json:"left_after"`
}

// Key is the key of the step in kv.
func (s Step) Key() string {
	return fmt.Sprintf("%s%s-%s-%d-%s", StepKey, KVName(s.Issue), s.Stage, s.Attempt, s.ID)
}

// Last is the work of the last worker on the step.
func (s Step) Last() StepWork {
	if len(s.Work) == 0 {
		return StepWork{}
	}
	return s.Work[len(s.Work)-1]
}

// with is the step with another work of the last worker.
func (s Step) with(w StepWork) Step {
	s.Work = append([]StepWork(nil), s.Work...)
	s.Work[len(s.Work)-1] = w
	s.Status = w.Status
	return s
}

// ReadSteps reads what kv holds of the steps of an issue. One that a later
// build wrote is an error, since a step that is done must not run again.
func ReadSteps(kv map[string]jsontext.Value, issue string) ([]Step, error) {
	var steps []Step
	for key, raw := range kv {
		m := map[string]Step{}
		if err := readMemory(raw, issue, m); err != nil {
			return nil, fmt.Errorf("kv %s: %w", key, err)
		}
		s := m[issue]
		if s.Key() != key {
			return nil, fmt.Errorf("kv %s holds %s", key, s.Key())
		}
		steps = append(steps, s)
	}
	return steps, nil
}

var stepID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,49}$`)

// IsStepID reports whether s is an id of a step, as converge-1.
func IsStepID(s string) bool { return stepID.MatchString(s) }

// StepPlan is what a step does now.
type StepPlan struct {
	// Skip is why there is nothing to do, or "".
	Skip string
	// Waits is what its worker waits for a person for in the runner, who
	// did not act yet, or "".
	Waits string
	// Step is what kv holds of the step from here on.
	Step Step
	// Attach is true when its worker may run already.
	Attach bool
}

// Follow is the worker, kept open, that goes on with the step, or "".
func (p StepPlan) Follow() string { return p.Step.Last().Follow }

// PlanStep decides what the step with the id does in the run of the claim.
// steps are those of the issue, over is the verdict with which another step
// ended the stage already, or "", and request makes the id of a start.
func PlanStep(cl Claim, rec Record, steps []Step, id, over string, now time.Time, request func() string) (StepPlan, error) {
	step := Step{V: MemoryVersion, Issue: cl.Issue, Stage: cl.Stage, Attempt: cl.Attempt, ID: id}
	found := false
	for _, s := range steps {
		if s.Key() == step.Key() {
			step, found = s, true
		}
	}
	last, mine := step.Last(), step.Run == cl.Run
	// A person set run on the issue since then.
	answered := rec.Granted.After(last.Ended)
	work := StepWork{Started: now, Status: StepRunning}
	switch {
	case !found && over != "":
		return StepPlan{Skip: "the stage ended with the verdict " + over}, nil
	case step.Status == StepDone && mine:
		return StepPlan{}, errors.New("it is done in this run already: each step of a workflow has an id of its own, also in a loop")
	case step.Status == StepDone:
		return StepPlan{Skip: "it is done"}, nil
	case step.Status == StepAsked && !answered:
		return StepPlan{Skip: "it waits for an answer"}, nil
	case step.Status == StepWaiting && !answered:
		return StepPlan{Waits: last.Reason}, nil
	case step.Status == StepRunning && found, step.Status == StepWaiting:
		step.Run = cl.Run
		last.Status = StepRunning
		return StepPlan{Step: step.with(last), Attach: true}, nil
	case step.Status == StepAsked, step.Status == StepPaused:
		work.Follow = last.Worker
	}
	work.Request = request()
	step.Run, step.Status = cl.Run, StepRunning
	step.Work = append(append([]StepWork(nil), step.Work...), work)
	return StepPlan{Step: step}, nil
}

// Report is what is known of a step when its worker ended, or was given up.
type Report struct {
	// Status is how the runner says that it ended, or "" when no one
	// waited until it did.
	Status  runner.Status
	Summary string
	ResetAt time.Time
	Worker  string
	Usage   runner.Usage
	Denied  []string
	// Unreachable is why the runner was not reached, or "".
	Unreachable string
	// Broken says what the step changed that its role may not.
	Broken error
	// Missing are the files that it should have left.
	Missing []string
	// Result is result.json, or nil when there is none, and Wrong why it is
	// none.
	Result *Result
	Wrong  error
	Heads  map[string]string
	Left   int
	Now    time.Time
}

// Kinds of the ends of a step that are not failures.
const (
	// EndCut: the step goes on in another run, which counts as a resume.
	EndCut = "cut"
	// EndPaused: it goes on later, which does not count.
	EndPaused = "paused"
	// EndWaiting: a person must act in the runner.
	EndWaiting = "waiting"
)

// StepEnd is how a step ended.
type StepEnd struct {
	Step Step
	// Reason is why the run of the stage ends here, or "" when it goes on.
	Reason string
	// Kind is what that means for the stage: EndCut, EndPaused, EndWaiting,
	// or "" for a failure.
	Kind string
	// Keep is true when the worker stays open.
	Keep bool
	// Pause is how long the agent is left alone, or 0.
	Pause time.Duration
}

// How long an agent is left alone whose provider does not say until when,
// and while the runner is not reached.
const (
	pauseDefault     = 15 * time.Minute
	pauseUnreachable = time.Minute
	pauseMost        = 24 * time.Hour
)

// What kv keeps of a reason, and how many refused prompts.
const (
	reasonMost = 2000
	deniedMost = 20
)

// EndStep decides how a step ended from what is known of it.
func EndStep(s Step, r Report) StepEnd {
	if r.Status == "" && r.Unreachable != "" {
		// Its worker may run on, so the step stays as it is.
		return StepEnd{Step: s, Reason: r.Unreachable, Kind: EndPaused, Keep: true, Pause: pauseUnreachable}
	}
	e := StepEnd{}
	w := s.Last()
	w.Ended, w.Usage, w.Denied, w.LeftAfter = r.Now, r.Usage, nil, r.Left
	for _, d := range r.Denied[:min(len(r.Denied), deniedMost)] {
		w.Denied = append(w.Denied, cutRunes(d, 200))
	}
	if r.Worker != "" {
		w.Worker = r.Worker
	}
	end := func(status StepStatus, reason string) {
		w.Status, w.Reason = status, cutRunes(reason, reasonMost)
		if status != StepDone && status != StepAsked {
			e.Reason = cmp.Or(w.Reason, "the runner says no more than "+string(r.Status))
		}
	}
	switch {
	case r.Status == "":
		end(StepCut, "it was cut off before its worker reported")
	case r.Status == runner.Interrupted:
		end(StepCut, r.Summary)
		e.Kind = EndCut
	case r.Status == runner.RateLimited:
		end(StepPaused, "the provider of the agent asked to wait: "+r.Summary)
		e.Kind, e.Keep, e.Pause = EndPaused, true, pauseDefault
		if !r.ResetAt.IsZero() {
			e.Pause = min(max(r.ResetAt.Sub(r.Now).Round(time.Second), time.Minute), pauseMost)
		}
	case r.Status == runner.Waiting:
		end(StepWaiting, r.Summary)
		e.Kind, e.Keep = EndWaiting, true
	case r.Status != runner.Done && r.Status != runner.Failed:
		end(StepFailed, "the runner gave the status "+string(r.Status)+", which this version does not know")
	case r.Broken != nil:
		end(StepFailed, r.Broken.Error())
	case r.Result != nil && r.Result.Verdict == NeedsInput:
		end(StepAsked, r.Result.Summary)
		e.Keep = true
	case r.Result != nil && r.Result.Verdict != Pass:
		// The stage ends here, so what the step should leave does not count.
		end(StepDone, r.Result.Summary)
	case r.Status == runner.Failed:
		end(StepFailed, "the agent could not finish: "+r.Summary)
	case r.Wrong != nil:
		end(StepFailed, r.Wrong.Error())
	case len(r.Missing) > 0:
		end(StepFailed, "it left no specs/"+s.Issue+"/"+strings.Join(r.Missing, ", "))
	default:
		end(StepDone, "")
		s.Heads = r.Heads
	}
	e.Step = s.with(w)
	return e
}

// Working is the step of the attempt of the claim that a worker may be at,
// or "": what it works in stays as it is.
func Working(cl Claim, steps []Step) string {
	for _, s := range steps {
		if s.Issue == cl.Issue && s.Stage == cl.Stage && s.Attempt == cl.Attempt && (s.Status == StepRunning || s.Status == StepWaiting) {
			return s.ID
		}
	}
	return ""
}

// Reopen makes the last step that was done in the attempt of the claim one
// that goes on, with why, as after a check of its work failed. It gives
// false when there is none.
func Reopen(cl Claim, steps []Step, reason string) (Step, bool) {
	s, ok := lastDone(cl, steps)
	if !ok {
		return Step{}, false
	}
	w := s.Last()
	w.Status, w.Reason = StepFailed, cutRunes(reason, reasonMost)
	return s.with(w), true
}

// lastDone is the last step that was done in the attempt of the claim.
func lastDone(cl Claim, steps []Step) (last Step, ok bool) {
	for _, s := range steps {
		if s.Issue == cl.Issue && s.Stage == cl.Stage && s.Attempt == cl.Attempt && s.Status == StepDone &&
			(!ok || s.Last().Ended.After(last.Last().Ended)) {
			last, ok = s, true
		}
	}
	return last, ok
}

// Progress reports whether the last step that was done in the attempt of
// the claim left fewer tasks than it found.
func Progress(cl Claim, steps []Step) bool {
	s, ok := lastDone(cl, steps)
	return ok && s.Last().LeftAfter < s.Last().LeftBefore
}

var openTask = regexp.MustCompile(`(?m)^[ \t]*[-*+] \[ \] `)

// TasksLeft counts the tasks of a tasks.md that are not done.
func TasksLeft(tasks []byte) int { return len(openTask.FindAll(tasks, -1)) }

// Spent are the tokens that count against the limits: those that the agent
// read, also into a cache, and wrote. What it reads from a cache is far
// cheaper, and is counted apart.
func Spent(u runner.Usage) (spent, cached int64) {
	for _, t := range u {
		spent += t.Input + t.CacheWrite + t.Output
		cached += t.CacheRead
	}
	return spent, cached
}

// Limit says which limit of tokens the issue reached, or "". Those that it
// used before a person last set run on it again do not count.
func Limit(cfg *config.Config, cl Claim, rec Record, steps []Step) string {
	var issue, stage int64
	for _, s := range steps {
		for _, w := range s.Work {
			if w.Started.Before(rec.Granted) {
				continue
			}
			n, _ := Spent(w.Usage)
			issue += n
			if s.Stage == cl.Stage && s.Attempt == cl.Attempt {
				stage += n
			}
		}
	}
	l := cfg.Limits
	switch {
	case issue >= int64(l.IssueTokens):
		return fmt.Sprintf("the issue used %s tokens, and limits.issue_tokens is %s", tokens(issue), tokens(int64(l.IssueTokens)))
	case l.StageTokens > 0 && stage >= int64(l.StageTokens):
		return fmt.Sprintf("the stage %s used %s tokens, and limits.stage_tokens is %s", cl.Stage, tokens(stage), tokens(int64(l.StageTokens)))
	}
	return ""
}

// TokensText says what each stage of an issue used, or "" for nothing.
func TokensText(cfg *config.Config, steps []Step) string {
	used := map[string]int64{}
	var all, cached int64
	for _, s := range steps {
		for _, w := range s.Work {
			n, c := Spent(w.Usage)
			used[s.Stage] += n
			all += n
			cached += c
		}
	}
	if all == 0 && cached == 0 {
		return ""
	}
	var parts []string
	for _, st := range cfg.Stages {
		if used[st.Name] > 0 {
			parts = append(parts, st.Name+" "+tokens(used[st.Name]))
		}
	}
	text := strings.Join(parts, ", ")
	if len(parts) != 1 {
		text = strings.TrimPrefix(text+"; "+tokens(all)+" in all", "; ")
	}
	if cached > 0 {
		text += ", and " + tokens(cached) + " read from caches"
	}
	return text
}

// tokens writes a number of tokens, as 812, 12k, or 1.3M.
func tokens(n int64) string {
	short := func(v float64, unit string) string {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + unit
	}
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 999_950:
		return short(float64(n)/1e3, "k")
	default:
		return short(float64(n)/1e6, "M")
	}
}

// cutRunes is text of at most n runes.
func cutRunes(text string, n int) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n])) + " …"
}

// Session is kv runner-<issue>: what the runner keeps the steps of one
// issue in. Request is the id that makes it, written down before the call.
type Session struct {
	V       int    `json:"v"`
	Issue   string `json:"issue"`
	Request string `json:"request"`
	// Run is the Run of the issue in Orca, once there is one.
	Run string `json:"run"`
}

// ReadSession reads the session of an issue; without one, it gives a new
// one that request makes the id of.
func ReadSession(raw jsontext.Value, issue string, request func() string) (Session, error) {
	s := Session{V: MemoryVersion, Issue: issue}
	if len(raw) > 0 && string(raw) != "null" {
		m := map[string]Session{}
		if err := readMemory(raw, issue, m); err != nil {
			return s, fmt.Errorf("kv runner-%s: %w", KVName(issue), err)
		}
		return m[issue], nil
	}
	s.Request = request()
	return s, nil
}
