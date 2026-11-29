// Package core decides what the flow does with each issue: what dispatch
// claims, resumes, cleans up, or leaves, from the issues of the tracker
// and what kv holds. It decides only; the component acts on it.
package core

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
)

// Issue is an issue as dispatch reads it from the tracker: the model of
// issues, and what dispatch needs besides.
type Issue struct {
	Key string `json:"key"`
	// Team is the key of the team that the issue is in now.
	Team string `json:"team"`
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
	// Priority is 1 for urgent to 4 for low, and 0 for none.
	Priority int `json:"priority"`
	// Gone is true for an issue that was deleted, archived, or trashed.
	Gone bool `json:"gone"`
}

// The values of Issue.Flow.
const (
	FlowOff     = "off"
	FlowRun     = "run"
	FlowStopped = "stopped"
)

// Claim is kv claim-<issue>: the stage that runs for an issue. The key of
// kv is in lowercase, so the claim holds the key of the issue as well.
type Claim struct {
	V        int             `json:"v"`
	Issue    string          `json:"issue"`
	Stage    string          `json:"stage"`
	Workflow string          `json:"workflow"`
	Attempt  int             `json:"attempt"`
	Settings config.Resolved `json:"settings"`
	Run      string          `json:"run"`
	State    string          `json:"state"`
	Target   string          `json:"target"`
	Started  time.Time       `json:"started"`
	Step     string          `json:"step,omitempty"`
	Worker   string          `json:"worker,omitempty"`
}

// ClaimVersion is the version of a claim that this build writes and reads.
const ClaimVersion = 1

// Record is kv issue-<issue>: what an issue keeps from stage to stage,
// until it is done.
type Record struct {
	V     int    `json:"v"`
	Issue string `json:"issue"`
	// Stage is the last stage that began.
	Stage string `json:"stage"`
	// Attempts, Rounds, and Resumes count, for each stage, its attempts,
	// its rejections, and its automatic resumes.
	Attempts map[string]int `json:"attempts,omitempty"`
	Rounds   map[string]int `json:"rounds,omitempty"`
	Resumes  map[string]int `json:"resumes,omitempty"`
}

// RunState is what opstruss runs says of the run of a claim.
type RunState string

// The states of a run that dispatch tells apart.
const (
	RunAlive RunState = "alive"
	RunDead  RunState = "dead"
)

// Input is what one tick of dispatch reads.
type Input struct {
	Config *config.Config
	Issues []Issue
	// Claims, Records, and Stopped are what kv holds, by the key of the
	// issue.
	Claims  map[string]Claim
	Records map[string]Record
	Stopped map[string]bool
	// Paused holds the agents whose provider asked to wait.
	Paused map[string]bool
	// Runs is the state of each run that a claim names.
	Runs map[string]RunState
	// Folders holds the issues with a folder in work_dir.
	Folders map[string]bool
	// Documents gives the documents that specs/<issue>/ of the workspace
	// holds.
	Documents func(issue string) map[string]bool
	// Fresh is false when a part of the file differs from what up
	// applied: then nothing is claimed.
	Fresh bool
	Now   time.Time
}

// Kind is what dispatch does with an issue.
type Kind string

// The kinds of actions, in the order of the reconcile table.
const (
	// Leave: the stage runs as it should.
	Leave Kind = "leave"
	// Cancel: the issue moved while its stage runs; the run is cancelled,
	// its worker stopped, and the claim dropped. The state stays.
	Cancel Kind = "cancel"
	// Drop: the stage ended; its claim goes.
	Drop Kind = "drop"
	// Release: the run is gone and the issue moved or left the flow; the
	// claim goes and its worker is let go.
	Release Kind = "release"
	// Resume: the run is gone but the issue waits for it; the stage goes
	// on from its last step.
	Resume Kind = "resume"
	// Cleanup: the folder of an issue that is done, gone, or in another
	// team is removed.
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
	// Claim: a stage is claimed for the issue.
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
	Attempt  int             `json:"attempt,omitempty"`
	Settings config.Resolved `json:"settings,omitzero"`
	// State is the state that the new claim expects: the queue of the
	// stage, or the working state of a stage that continues.
	State string `json:"state,omitempty"`
	// To is the state that Otherwise moves the issue to.
	To string `json:"to,omitempty"`
	// Run and Worker name what Cancel and Release stop and let go.
	Run      string   `json:"run,omitempty"`
	Worker   string   `json:"worker,omitempty"`
	Blockers []string `json:"blockers,omitempty"`
	Reason   string   `json:"reason,omitempty"`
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
	for k := range in.Claims {
		keys[k] = true
	}
	for k := range in.Folders {
		keys[k] = true
	}
	var acts []Action
	var continues, candidates []Action
	held := 0
	for _, key := range sortedKeys(keys) {
		is, known := issues[key]
		inTeam := known && !is.Gone && is.Team == c.Tracker.Team
		if cl, claimed := in.Claims[key]; claimed {
			alive := in.Runs[cl.Run] == RunAlive || cl.Run == "" && in.Now.Sub(cl.Started) < claimTTL
			expected := inTeam && (is.State == cl.State || cl.Target != "" && is.State == cl.Target)
			switch {
			case alive && expected: // 1
				acts = append(acts, Action{Kind: Leave, Issue: key, Stage: cl.Stage})
				held++
			case alive: // 2
				acts = append(acts, Action{Kind: Cancel, Issue: key, Stage: cl.Stage, Run: cl.Run, Worker: cl.Worker,
					Reason: "the issue moved while the stage ran"})
			case inTeam && cl.Target != "" && is.State == cl.Target: // 3
				acts = append(acts, Action{Kind: Drop, Issue: key, Stage: cl.Stage})
			case !inTeam || is.Flow != FlowRun || !expected: // 4
				acts = append(acts, Action{Kind: Release, Issue: key, Stage: cl.Stage, Worker: cl.Worker})
			default: // 5
				acts = append(acts, Action{Kind: Resume, Issue: key, Stage: cl.Stage, Workflow: cl.Workflow,
					Attempt: cl.Attempt, Settings: cl.Settings, State: cl.State})
				held++
			}
			continue
		}
		if in.Folders[key] && (!inTeam || is.StateType == "completed" || is.StateType == "canceled") { // 6
			acts = append(acts, Action{Kind: Cleanup, Issue: key})
			continue
		}
		if !inTeam || is.Flow != FlowRun { // 11
			continue
		}
		if in.Stopped[key] { // 7, then the rows below
			acts = append(acts, Action{Kind: Reinstall, Issue: key})
		}
		if owner := c.workingStage(is.State); owner != nil { // 8
			st := owner
			rec := in.Records[key]
			if last := c.stage(rec.Stage); last != nil && last.Working == is.State {
				st = last
			}
			continues = append(continues, Action{Kind: Continue, Issue: key, Stage: st.Name, State: is.State})
			continue
		}
		st := c.queueStage(is.State)
		if st == nil { // 11: a state of people, or one the file does not name
			continue
		}
		if len(is.BlockedBy) > 0 { // 9
			if cycle := blockCycle(key, issues); cycle != "" {
				acts = append(acts, Action{Kind: Stop, Issue: key, Reason: "blocked_by goes in a circle: " + cycle})
			} else {
				acts = append(acts, Action{Kind: Blocked, Issue: key, Blockers: slices.Clone(is.BlockedBy)})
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
		if !in.Fresh {
			acts = append(acts, Action{Kind: Hold, Issue: a.Issue, Stage: a.Stage,
				Reason: "opstruss-flow.yaml changed since opstruss up; run opstruss up -d"})
			continue
		}
		if room <= 0 {
			acts = append(acts, Action{Kind: Hold, Issue: a.Issue, Stage: a.Stage, Reason: "no room: limits.active_issues"})
			continue
		}
		act := c.prepare(a, issues[a.Issue], in)
		acts = append(acts, act)
		if act.Kind == NewClaim || act.Kind == Continue {
			room--
		}
	}
	return acts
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
	if is.Type != "" && c.Types[is.Type] == nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: fmt.Sprintf("the label type:%s names no type of opstruss-flow.yaml", is.Type)}
	}
	if is.Profile != "" && c.Profiles[is.Profile] == nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: fmt.Sprintf("the label profile:%s names no profile of opstruss-flow.yaml", is.Profile)}
	}
	if st.Gate != nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: "the stage has a gate, which this version does not run yet"}
	}
	if a.Kind == NewClaim {
		requires := st.Requires
		if t := c.Types[typ]; t != nil && t.Requires != nil {
			requires = *t.Requires
		}
		if missing := c.missing(a.Issue, requires, in); len(missing) > 0 {
			return Action{Kind: Otherwise, Issue: a.Issue, Stage: a.Stage, To: st.Otherwise,
				Reason: "specs/" + a.Issue + "/ lacks " + strings.Join(missing, ", ")}
		}
	}
	r, err := c.Resolve(st.SettingsName(), is.Profile)
	if err != nil {
		return Action{Kind: Stop, Issue: a.Issue, Stage: a.Stage, Reason: err.Error()}
	}
	if in.Paused[r.Agent] {
		return Action{Kind: Hold, Issue: a.Issue, Stage: a.Stage, Reason: "the provider of the agent " + r.Agent + " asked to wait"}
	}
	a.Settings = r
	a.Workflow = "builtin"
	if t := c.Types[typ]; t != nil && t.Workflows[st.Name] != "" {
		a.Workflow = t.Workflows[st.Name]
	}
	rec := in.Records[a.Issue]
	a.Attempt = rec.Attempts[st.Name] + 1
	if a.Kind == Continue && rec.Stage == st.Name && rec.Attempts[st.Name] > 0 {
		// The attempt that was cut off goes on.
		a.Attempt = rec.Attempts[st.Name]
	}
	return a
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

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
