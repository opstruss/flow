// Package core decides what the flow does with each issue: what dispatch
// claims, resumes, cleans up, or leaves, from the issues of the tracker
// and what kv holds. It decides only; the component acts on it.
package core

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
)

// Issue is an issue of the team as dispatch reads it from the tracker: the
// model of issues, and what dispatch needs besides. One that the tracker
// leaves out was deleted or archived, or is in another team now.
type Issue struct {
	Key string `json:"key"`
	// Outside is true for an issue that is not in the project of the
	// workspace: no stage is for it, but what it left here stays.
	Outside bool `json:"outside"`
	// State is the key of its state in states, or "" for a state that the
	// file does not name; StateType is the type of the state either way.
	State     string `json:"state"`
	StateType string `json:"state_type"`
	// Flow is off, run, or stopped: the label of the group flow.
	Flow string `json:"flow"`
	// BlockedBy holds the keys of the issues that block it and are not
	// done.
	BlockedBy []string `json:"blocked_by"`
	Type      string   `json:"type"`
	Profile   string   `json:"profile"`
	// Unclear says that it has several types, or profiles, or is "".
	Unclear string `json:"unclear"`
	// Priority is 1 for urgent to 4 for low, and 0 for none.
	Priority int `json:"priority"`
}

// The values of Issue.Flow.
const (
	FlowOff     = "off"
	FlowRun     = "run"
	FlowStopped = "stopped"
)

// RunState is what opstruss runs says of the run of a claim.
type RunState string

// The states of a run that dispatch tells apart.
const (
	RunAlive RunState = "alive"
	// RunDead ended on its own, as a stage that failed.
	RunDead RunState = "dead"
	// RunCut ended with the daemon or the machine.
	RunCut RunState = "cut"
	// RunCancelled ended with opstruss runs cancel.
	RunCancelled RunState = "cancelled"
)

// Input is what one tick of dispatch reads.
type Input struct {
	Config *config.Config
	Issues []Issue
	// Memory is what kv holds of the issues.
	Memory
	// Runs is the state of each run that a claim names; one that it lacks
	// was cut.
	Runs map[string]RunState
	// Folders holds the issues with a folder in work_dir.
	Folders map[string]bool
	// Documents gives the documents that specs/<issue>/ of the workspace
	// holds.
	Documents func(issue string) map[string]bool
	// Logins are the accounts of the identities, as opstruss up found them.
	Logins map[string]string
	// Stale names the parts of the file that differ from what opstruss up
	// applied; while there are any, nothing is claimed.
	Stale []string
	Now   time.Time
	// Run is the run of dispatch.
	Run string
}

// Kind is what dispatch does with an issue.
type Kind string

// The kinds of actions, in the order of the reconcile table.
const (
	// Leave: the stage runs as it should.
	Leave Kind = "leave"
	// Cancel: the issue moved while its stage runs; the run is cancelled,
	// which stops its worker and drops the claim. The state stays.
	Cancel Kind = "cancel"
	// Drop: the stage ended; its claim goes.
	Drop Kind = "drop"
	// Release: the run is gone and the issue moved or left the flow; the
	// claim goes and its worker is let go.
	Release Kind = "release"
	// Resume: the run is gone but the issue waits for it; the stage goes
	// on from its last step.
	Resume Kind = "resume"
	// Cleanup: what is left here of an issue that is done, or that the
	// tracker leaves out, is removed.
	Cleanup Kind = "cleanup"
	// Reinstall: a person set run again on a stopped issue.
	Reinstall Kind = "reinstall"
	// Continue: an issue in a working state without a claim; its stage is
	// claimed again.
	Continue Kind = "continue"
	// Blocked: the issue waits for the issues that block it.
	Blocked Kind = "blocked"
	// Stop: the issue cannot go on; it stops with the reason.
	Stop Kind = "stop"
	// NewClaim: a stage is claimed for the issue.
	NewClaim Kind = "claim"
	// Otherwise: the stage requires documents that the issue lacks; it
	// moves to the state otherwise names.
	Otherwise Kind = "otherwise"
	// Hold: claims wait, as for room or a paused agent.
	Hold Kind = "hold"
)

// Action is one thing that dispatch does.
type Action struct {
	Kind     Kind            `json:"kind"`
	Issue    string          `json:"issue"`
	Stage    string          `json:"stage,omitempty"`
	Workflow string          `json:"workflow,omitempty"`
	Attempt  int             `json:"attempt,omitzero"`
	Settings config.Resolved `json:"settings,omitzero"`
	// Identities are those that the stage acts as.
	Identities Identities `json:"identities,omitzero"`
	// Resumes counts how often the attempt ended before its stage did and
	// went on, this time included. The end of the daemon or the machine
	// does not count.
	Resumes int `json:"resumes,omitzero"`
	// State is the state that the new claim expects: the queue of the
	// stage, or the working state of a stage that continues; and the one
	// that Otherwise moves the issue from.
	State string `json:"state,omitempty"`
	// To is the state that Otherwise moves the issue to.
	To string `json:"to,omitempty"`
	// Run is the run that Cancel cancels. Worker is the worker that Drop,
	// Release, Stop, and Reinstall let go, and that Resume and Continue go
	// on with.
	Run      string   `json:"run,omitempty"`
	Worker   string   `json:"worker,omitempty"`
	Blockers []string `json:"blockers,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

// String writes the action as a line of the log.
func (a Action) String() string {
	s := a.Issue + ": " + string(a.Kind)
	if a.Stage != "" {
		s += " " + a.Stage
	}
	switch a.Kind {
	case NewClaim, Continue, Resume:
		s += fmt.Sprintf(", attempt %d, %s %s %s", a.Attempt, a.Settings.Agent, a.Settings.Model, a.Settings.Effort)
		if a.Resumes > 0 {
			s += fmt.Sprintf(", resume %d", a.Resumes)
		}
	case Otherwise:
		s += " to " + a.To
	case Blocked:
		s += " by " + strings.Join(a.Blockers, ", ")
	}
	if a.Reason != "" {
		s += ": " + a.Reason
	}
	return s
}

// claimTTL is how long a claim without a run counts as alive: dispatch
// writes it, then asks the daemon for the run.
const claimTTL = 2 * time.Minute

// Plan gives the actions of one tick: for each issue, the first row of the
// reconcile table that matches, then the claims, from the lowest stage
// and the highest priority, while there is room.
func Plan(in Input) []Action {
	c := &configView{in.Config}
	issues := map[string]Issue{}
	for _, is := range in.Issues {
		issues[is.Key] = is
	}
	keys := map[string]bool{}
	for k := range issues {
		keys[k] = true
	}
	for _, k := range in.Kept() {
		keys[k] = true
	}
	var acts []Action
	var continues, candidates []Action
	held := 0
	for _, key := range slices.SortedFunc(maps.Keys(keys), CompareKeys) {
		is, known := issues[key]
		here := known && !is.Outside
		if why, bad := in.Unreadable[key]; bad {
			// What kv holds may be a stage that runs, so it takes room.
			acts = append(acts, Action{Kind: Hold, Issue: key, Reason: why})
			held++
			continue
		}
		if cl, claimed := in.Claims[key]; claimed {
			run := in.runOf(cl)
			alive := run == RunAlive
			if run == RunDead && cl.Free {
				run = RunCut
			}
			expected := here && (is.State == cl.State || cl.Target != "" && is.State == cl.Target)
			worker := cl.Worker
			mark, stopped := in.Stopped[key]
			if stopped {
				// It may wait for the answer of a person.
				worker = ""
			}
			switch {
			case alive && (expected || cl.Run == ""): // 1
				acts = append(acts, Action{Kind: Leave, Issue: key, Stage: cl.Stage})
				held++
			case alive: // 2
				acts = append(acts, Action{Kind: Cancel, Issue: key, Stage: cl.Stage, Run: cl.Run,
					Reason: "the issue moved while the stage ran"})
				held++
			case known && stopped && !mark.Told:
				acts = append(acts, stopAgain(mark))
			case stopped: // 4: a person may have set run again, which 7 sees without the claim
				acts = append(acts, Action{Kind: Release, Issue: key, Stage: cl.Stage})
			case here && cl.Target != "" && is.State == cl.Target: // 3
				acts = append(acts, Action{Kind: Drop, Issue: key, Stage: cl.Stage, Worker: worker})
			case !expected || is.Flow != FlowRun: // 4
				acts = append(acts, Action{Kind: Release, Issue: key, Stage: cl.Stage, Worker: worker})
			case len(in.Stale) > 0:
				acts = append(acts, Action{Kind: Hold, Issue: key, Stage: cl.Stage, Reason: StaleReason(in.Stale)})
				held++
			case in.Paused[cl.Settings.Agent] != "":
				acts = append(acts, Action{Kind: Hold, Issue: key, Stage: cl.Stage, Reason: in.pausedReason(cl.Settings.Agent)})
				held++
			case run == RunCancelled: // 5, by a person
				acts = append(acts, Action{Kind: Stop, Issue: key, Stage: cl.Stage, Worker: worker,
					Reason: "the run " + cl.Run + " of the stage " + cl.Stage + " was cancelled"})
			case run == RunDead && cl.Resumes >= c.Limits.Resumes: // 5, at the limit
				acts = append(acts, Action{Kind: Stop, Issue: key, Stage: cl.Stage, Worker: worker, Reason: c.cutOff(cl.Stage, cl.Resumes, cl.Cut)})
			default: // 5
				resumes := cl.Resumes
				if run == RunDead {
					resumes++
				}
				acts = append(acts, Action{Kind: Resume, Issue: key, Stage: cl.Stage, Workflow: cl.Workflow,
					Attempt: cl.Attempt, Settings: cl.Settings, Identities: cl.Identities, State: cl.State, Resumes: resumes, Worker: cl.Worker, Reason: cl.Cut})
				held++
			}
			continue
		}
		mark, stopped := in.Stopped[key]
		_, record := in.Records[key]
		if (in.Folders[key] || record || stopped) && (!known || is.StateType == "completed" || is.StateType == "canceled") { // 6
			acts = append(acts, Action{Kind: Cleanup, Issue: key})
			continue
		}
		if stopped && !mark.Told {
			acts = append(acts, stopAgain(mark))
			continue
		}
		if !here || is.Flow != FlowRun { // 11
			continue
		}
		goesOn := c.goesOn(is, in)
		if stopped { // 7, then the rows below
			re := Action{Kind: Reinstall, Issue: key}
			if goesOn == nil {
				// No step waits for the answer any more.
				re.Worker = mark.Worker
			}
			acts = append(acts, re)
		}
		if goesOn != nil { // 8
			continues = append(continues, Action{Kind: Continue, Issue: key, Stage: goesOn.Name, State: is.State, Worker: mark.Worker})
			continue
		}
		st := c.queueStage(is.State)
		if st == nil { // 11: a state of people, or one the file does not name
			continue
		}
		if len(is.BlockedBy) > 0 { // 9
			if cycle := blockCycle(key, issues); cycle != "" {
				acts = append(acts, Action{Kind: Stop, Issue: key, Stage: st.Name, Reason: "blocked_by goes in a circle: " + cycle})
			} else {
				acts = append(acts, Action{Kind: Blocked, Issue: key, Stage: st.Name, Blockers: slices.Clone(is.BlockedBy)})
			}
			continue
		}
		candidates = append(candidates, Action{Kind: NewClaim, Issue: key, Stage: st.Name, State: is.State}) // 10
	}
	stageIndex := map[string]int{}
	for i, s := range c.Stages {
		stageIndex[s.Name] = i
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if stageIndex[a.Stage] != stageIndex[b.Stage] {
			return stageIndex[a.Stage] > stageIndex[b.Stage]
		}
		return priorityRank(issues[a.Issue].Priority) < priorityRank(issues[b.Issue].Priority)
	})
	room := c.Limits.ActiveIssues - held
	for _, a := range append(continues, candidates...) {
		if len(in.Stale) > 0 {
			acts = append(acts, Action{Kind: Hold, Issue: a.Issue, Stage: a.Stage, Reason: StaleReason(in.Stale)})
			continue
		}
		act := c.prepare(a, issues[a.Issue], in)
		if act.Kind == NewClaim || act.Kind == Continue {
			if room <= 0 {
				act = Action{Kind: Hold, Issue: a.Issue, Stage: a.Stage, Reason: "no room: limits.active_issues"}
			}
			room--
		}
		acts = append(acts, act)
	}
	return acts
}

// Kept are the issues that this machine keeps something of: in kv, or a
// folder.
func (in Input) Kept() []string {
	keys := map[string]bool{}
	for k := range in.Claims {
		keys[k] = true
	}
	for k := range in.Records {
		keys[k] = true
	}
	for k := range in.Stopped {
		keys[k] = true
	}
	for k := range in.Unreadable {
		keys[k] = true
	}
	for k := range in.Folders {
		keys[k] = true
	}
	return slices.SortedFunc(maps.Keys(keys), CompareKeys)
}

// stopAgain goes on with a stop that was cut off.
func stopAgain(mark Stopped) Action {
	return Action{Kind: Stop, Issue: mark.Issue, Stage: mark.Stage, Reason: mark.Reason}
}

// runOf is the state of the run of a claim. A claim without one is of a
// dispatch that asks for the run, or that was cut before it could.
func (in Input) runOf(cl Claim) RunState {
	if cl.Run == "" && in.Now.Sub(cl.Started) < claimTTL {
		return RunAlive
	}
	if s, ok := in.Runs[cl.Run]; ok {
		return s
	}
	return RunCut
}

// goesOn is the stage that an issue without a claim goes on with: the one
// that works in its state, the last stage of the issue first; or one that
// stopped, and has no state to work in but its queue. It is nil for an
// issue that no stage had begun.
func (c *configView) goesOn(is Issue, in Input) *config.Stage {
	rec := in.Records[is.Key]
	last := c.stage(rec.Stage)
	if owner := c.workingStage(is.State); owner != nil {
		if last != nil && last.Working == is.State {
			return last
		}
		return owner
	}
	mark, stopped := in.Stopped[is.Key]
	if stopped && last != nil && last.Working == "" && last.Queue == is.State && mark.Stage == last.Name && rec.began(last.Name) {
		return last
	}
	return nil
}

// prepare checks a claim of a stage, and resolves its settings: an issue
// that lacks a document that the stage requires goes to otherwise, and
// one whose type or profile the file does not have stops.
func (c *configView) prepare(a Action, is Issue, in Input) Action {
	st := c.stage(a.Stage)
	typ := is.Type
	if typ == "" {
		typ = c.Defaults.Type
	}
	if is.Unclear != "" {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: is.Unclear}
	}
	if is.Type != "" && c.Types[is.Type] == nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: fmt.Sprintf("the label type:%s names no type of opstruss-flow.yaml", is.Type)}
	}
	if is.Profile != "" && c.Profiles[is.Profile] == nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: fmt.Sprintf("the label profile:%s names no profile of opstruss-flow.yaml", is.Profile)}
	}
	if st.Gate != nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: "the stage has a gate, which this version does not run yet"}
	}
	if a.Kind == NewClaim && len(st.Requires) > 0 {
		requires := st.Requires
		if t := c.Types[typ]; t != nil && t.Requires != nil {
			requires = *t.Requires
		}
		if missing := c.missing(a.Issue, requires, in); len(missing) > 0 {
			return Action{Kind: Otherwise, Issue: a.Issue, Stage: a.Stage, State: a.State, To: st.Otherwise,
				Reason: "specs/" + a.Issue + "/ lacks " + strings.Join(missing, ", ")}
		}
	}
	r, err := c.Resolve(st.SettingsName(), is.Profile)
	if err != nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: err.Error()}
	}
	if in.Paused[r.Agent] != "" {
		return Action{Kind: Hold, Issue: a.Issue, Stage: a.Stage, Reason: in.pausedReason(r.Agent)}
	}
	a.Settings = r
	if a.Identities, err = c.identities(st, is.Profile, in.Records[a.Issue], in.Logins); err != nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: err.Error()}
	}
	a.Workflow = "builtin"
	if t := c.Types[typ]; t != nil && t.Workflows[st.Name] != "" {
		a.Workflow = t.Workflows[st.Name]
	}
	rec := in.Records[a.Issue]
	a.Attempt = rec.Attempts[st.Name] + 1
	if a.Kind == Continue && rec.Stage == st.Name && rec.began(st.Name) {
		// The attempt that was cut off goes on. A person who sets run
		// again starts the count of its resumes over.
		a.Attempt = rec.Attempts[st.Name]
		if _, again := in.Stopped[a.Issue]; !again {
			n := rec.Resumes[st.Name]
			if n >= c.Limits.Resumes {
				return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: c.cutOff(st.Name, n, "")}
			}
			a.Resumes = n + 1
		}
	}
	return a
}

// identities are those that a stage acts as, for an issue with a profile. An
// issue keeps its author and its reviewer, since a reviewer who changes
// leaves a request for changes that goes on blocking the merge. The account
// that reviews is not the one that wrote the code.
func (c *configView) identities(st *config.Stage, profile string, rec Record, logins map[string]string) (Identities, error) {
	var ids Identities
	role := c.Roles[st.Role]
	author := cmp.Or(rec.Author, c.IdentityFor("author", profile))
	if role.Code == "write" || can(role, "reply") || st.Kind == "merge" {
		ids.Author = author
	}
	if can(role, "review") {
		ids.Reviewer = cmp.Or(rec.Reviewer, c.IdentityFor("reviewer", profile))
	}
	if st.Kind == "merge" {
		ids.Merger = c.IdentityFor("merger", profile)
	}
	for _, name := range []string{ids.Author, ids.Reviewer, ids.Merger} {
		if name != "" && c.Identities[name] == nil {
			return ids, fmt.Errorf("the identity %s of the issue is not in identities any more", name)
		}
	}
	if ids.Reviewer != "" && author != "" {
		switch a, r := logins[author], logins[ids.Reviewer]; {
		case author == ids.Reviewer:
			return ids, fmt.Errorf("the identity %s wrote the code of the issue, and cannot review it", author)
		case a != "" && strings.EqualFold(a, r):
			return ids, fmt.Errorf("the identities %s and %s are both the account %s, which cannot review its own code", author, ids.Reviewer, a)
		}
	}
	return ids, nil
}

// cutOff is why an issue stops whose stage was resumed as often as the
// limits allow, with why its last run ended.
func (c *configView) cutOff(stage string, resumes int, why string) string {
	s := fmt.Sprintf("the run of the stage %s ended before the stage did, after %d resumes, which is limits.resumes", stage, resumes)
	if why != "" {
		s += ": " + why
	}
	return s
}

// StaleReason says that the file changed since opstruss up applied it.
func StaleReason(parts []string) string {
	return "opstruss-flow.yaml changed since opstruss up applied it (" + strings.Join(parts, ", ") + "); run opstruss up -d"
}

func (in Input) pausedReason(agent string) string {
	return "the agent " + agent + " waits: " + in.Paused[agent]
}

func (c *configView) missing(issue string, requires []string, in Input) []string {
	if len(requires) == 0 {
		return nil
	}
	var have map[string]bool
	if in.Documents != nil {
		have = in.Documents(issue)
	}
	var missing []string
	for _, d := range requires {
		if !have[d] {
			missing = append(missing, d)
		}
	}
	return missing
}

// configView adds to the file what dispatch asks of it.
type configView struct{ *config.Config }

func (c *configView) stage(name string) *config.Stage {
	for _, s := range c.Stages {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// queueStage is the stage that takes issues from the state.
func (c *configView) queueStage(state string) *config.Stage {
	for _, s := range c.Stages {
		if state != "" && s.Queue == state {
			return s
		}
	}
	return nil
}

// workingStage is the first stage that works in the state.
func (c *configView) workingStage(state string) *config.Stage {
	for _, s := range c.Stages {
		if state != "" && s.Working == state {
			return s
		}
	}
	return nil
}

// priorityRank orders priorities from urgent to none.
func priorityRank(p int) int {
	if p <= 0 {
		return 5
	}
	return p
}

// blockCycle finds a circle of blocked_by through the issue, among the
// issues that dispatch read.
func blockCycle(start string, issues map[string]Issue) string {
	var path []string
	seen := map[string]bool{}
	var visit func(k string) bool
	visit = func(k string) bool {
		path = append(path, k)
		for _, b := range issues[k].BlockedBy {
			if b == start {
				path = append(path, b)
				return true
			}
			if !seen[b] {
				seen[b] = true
				if visit(b) {
					return true
				}
			}
		}
		path = path[:len(path)-1]
		return false
	}
	if visit(start) {
		return strings.Join(path, " → ")
	}
	return ""
}
