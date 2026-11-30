package plugin

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/tracker/linear"
)

// The tasks of the plugin core.
func init() {
	tasks["core"]["dispatch"] = coreDispatch
}

// linearURL is the API of Linear, or a fake of it in tests.
var linearURL = linear.API

// applied are the outputs of the setup units: what opstruss up applied.
type applied struct {
	Tracker    tracker.Applied        `json:"tracker"`
	Repos      map[string]appliedPart `json:"repos"`
	Identities map[string]appliedPart `json:"identities"`
	Skill      appliedPart            `json:"skill"`
}

// appliedPart is what dispatch reads of the outputs of a setup unit.
type appliedPart struct {
	Digest string `json:"digest"`
}

// stale names the parts of the file that differ from what opstruss up
// applied, besides the tracker.
func (a applied) stale(cfg *config.Config) []string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Repos)) {
		if a.Repos[name].Digest != cfg.Digest(config.UnitRepo, name) {
			parts = append(parts, "repos."+name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Identities)) {
		if a.Identities[name].Digest != cfg.Digest(config.UnitIdentity, name) {
			parts = append(parts, "identities."+name)
		}
	}
	if a.Skill.Digest != cfg.Digest(config.UnitSkill, "") {
		parts = append(parts, "agents")
	}
	return parts
}

// tracker is the tracker of the workspace, as opstruss up applied it.
func (c *Call) tracker(cfg *config.Config, a tracker.Applied) (tracker.Tracker, error) {
	switch {
	case a.Digest == "":
		return nil, errors.New("opstruss up has not set the tracker up yet; run opstruss up -d")
	case a.Digest != cfg.Digest(config.UnitTracker, ""):
		return nil, errors.New(core.StaleReason([]string{"tracker, flow.label, states, types, profiles"}))
	case a.Team == "" || a.Labels[tracker.GroupFlow][core.FlowRun] == "":
		return nil, errors.New("the outputs of the unit tracker name no team, or no label run; run opstruss up -d")
	}
	credentials, err := c.credentials()
	if err != nil {
		return nil, err
	}
	t := &linear.Tracker{Client: linear.Client{URL: linearURL}, Key: cfg.Tracker.Team, Project: cfg.Tracker.Project, Applied: a}
	secret := "linear"
	if name := cfg.Tracker.Identity; name != "" {
		id := cfg.Identities[name]
		if id.Kind == "linear-app" {
			return nil, fmt.Errorf("tracker.identity %s is of kind linear-app, which this version does not use yet", name)
		}
		secret = id.Secret
	}
	if t.Client.Key = credentials[secret]; t.Client.Key == "" {
		return nil, fmt.Errorf("no secret %s in credentials of the unit flow in opstruss.yaml, which holds the API key of the tracker", secret)
	}
	return t, nil
}

// credentials are the values of the secrets that the file names.
func (c *Call) credentials() (map[string]string, error) {
	var m map[string]string
	return m, c.input("credentials", &m)
}

// workDir is work_dir of the workspace at root.
func workDir(cfg *config.Config, root string) (string, error) {
	return cfg.WorkDir(root, os.Getenv("OPSTRUSS_PROJECT"), runtime.GOOS)
}

// dispatched are the outputs of dispatch: what the component writes, and
// how long it waits for the tracker, as 5m0s, or "" to go on.
type dispatched struct {
	core.Writes
	Wait string `json:"wait"`
}

// coreDispatch reads the issues in one query, and decides what each one
// needs. The claims that it reads are those that the component read before
// the call, so that the tracker is read after them: a stage writes where it
// goes to its claim before it moves the issue.
func coreDispatch(c *Call) error {
	cfg, err := c.Config()
	if err != nil {
		return err
	}
	var in struct {
		root, waiting string
		applied       applied
	}
	for name, v := range map[string]any{"root": &in.root, "waiting": &in.waiting, "applied": &in.applied} {
		if err := c.input(name, v); err != nil {
			return err
		}
	}
	kv := map[string]jsontext.Value{}
	for _, name := range []string{"claims", "records", "stopped", "paused"} {
		var part map[string]jsontext.Value
		if err := c.input(name, &part); err != nil {
			return err
		}
		maps.Copy(kv, part)
	}
	if in.waiting != "" {
		c.logf("the tracker asked to wait, at %s", in.waiting)
		return c.WriteOutputs(dispatched{Writes: core.WritesOf(core.Input{}, nil, nil)})
	}
	tr, err := c.tracker(cfg, in.applied.Tracker)
	if err != nil {
		return err
	}
	work, err := workDir(cfg, in.root)
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	input, err := readTick(ctx, cfg, tr, in.root, work, kv)
	if wait, ok := tracker.RetryAfter(err); ok {
		c.logf("%v; dispatch waits %s", err, wait)
		return c.WriteOutputs(dispatched{Writes: core.WritesOf(core.Input{}, nil, nil), Wait: wait.String()})
	}
	if err != nil {
		return err
	}
	input.Stale = in.applied.stale(cfg)
	acts := core.Plan(input)
	for _, a := range acts {
		c.logf("%s", a)
	}
	return c.WriteOutputs(dispatched{Writes: core.WritesOf(input, kv, acts)})
}

// readTick reads what one tick of dispatch decides from: what kv holds,
// the folders, the runs that the claims name, then the issues.
func readTick(ctx context.Context, cfg *config.Config, tr tracker.Tracker, root, work string, kv map[string]jsontext.Value) (core.Input, error) {
	in := core.Input{Config: cfg, Memory: core.ReadMemory(kv), Now: time.Now().UTC(),
		Documents: func(issue string) map[string]bool { return core.Documents(root, issue) }}
	var err error
	if in.Folders, err = core.IssueFolders(work, cfg.Tracker.Team); err != nil {
		return in, err
	}
	keys := map[string]bool{}
	runs := false
	for k, cl := range in.Claims {
		keys[k] = true
		runs = runs || cl.Run != ""
	}
	for k := range in.Folders {
		keys[k] = true
	}
	if runs {
		if in.Runs, err = runStates(ctx, root); err != nil {
			return in, err
		}
	}
	in.Issues, err = tr.Issues(ctx, slices.SortedFunc(maps.Keys(keys), core.CompareKeys))
	return in, err
}

// logf writes a line to the log of the run.
func (c *Call) logf(format string, args ...any) {
	if c.Log != nil {
		_, _ = fmt.Fprintf(c.Log, format+"\n", args...)
	}
}
