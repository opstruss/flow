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
	"github.com/opstruss/flow/internal/workspace"
)

// The tasks of the plugin core.
func init() {
	tasks["core"]["dispatch"] = coreDispatch
}

// linearURL is the API of Linear, or a fake of it in tests.
var linearURL = linear.API

// applied are the outputs of the setup units: what opstruss up applied.
type applied struct {
	Tracker    tracker.Applied
	Repos      map[string]appliedPart
	Identities map[string]appliedPart
	Skill      appliedPart
}

// appliedPart is what dispatch reads of the outputs of a setup unit: Login
// is of an identity.
type appliedPart struct {
	Digest string `json:"digest"`
	Login  string `json:"login"`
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
	client, err := c.linear(cfg, cfg.Tracker.Identity)
	if err != nil {
		return nil, err
	}
	return &linear.Tracker{Client: client, Key: cfg.Tracker.Team, Project: cfg.Tracker.Project, Applied: a}, nil
}

// linear is the API of Linear, as an identity, or with the API key in the
// secret linear for "".
func (c *Call) linear(cfg *config.Config, identity string) (linear.Client, error) {
	credentials, err := c.credentials()
	if err != nil {
		return linear.Client{}, err
	}
	secret := "linear"
	if identity != "" {
		id := cfg.Identities[identity]
		switch {
		case id == nil:
			return linear.Client{}, fmt.Errorf("no identity %q", identity)
		case id.Kind == "linear-app":
			return linear.Client{}, fmt.Errorf("the identity %s is of kind linear-app, which this version does not use yet", identity)
		}
		secret = id.Secret
	}
	if credentials[secret] == "" {
		return linear.Client{}, fmt.Errorf("no secret %s in credentials of the unit flow in opstruss.yaml, which holds the API key of the tracker", secret)
	}
	return linear.Client{URL: linearURL, Key: credentials[secret]}, nil
}

// credentials are the values of the secrets that the file names.
func (c *Call) credentials() (map[string]string, error) {
	var m map[string]string
	err := c.input("credentials", &m)
	return m, err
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
	var root, waiting string
	var a applied
	for name, v := range map[string]any{"root": &root, "waiting": &waiting, "tracker": &a.Tracker, "repos": &a.Repos,
		"identities": &a.Identities, "skill": &a.Skill} {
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
	if waiting != "" {
		c.logf("the tracker asked to wait, at %s", waiting)
		return c.WriteOutputs(dispatched{Writes: core.WritesOf(core.Input{}, nil, nil)})
	}
	tr, err := c.tracker(cfg, a.Tracker)
	if err != nil {
		return err
	}
	work, err := workDir(cfg, root)
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	input, err := readTick(ctx, cfg, tr, root, work, kv)
	if wait, ok := tracker.RetryAfter(err); ok {
		c.logf("%v; dispatch waits %s", err, wait)
		return c.WriteOutputs(dispatched{Writes: core.WritesOf(core.Input{}, nil, nil), Wait: wait.String()})
	}
	if err != nil {
		return err
	}
	input.Stale, input.Logins = a.stale(cfg), map[string]string{}
	for name, id := range a.Identities {
		if is := cfg.Identities[name]; is != nil && is.Forge() {
			input.Logins[name] = id.Login
		}
	}
	acts := core.Plan(input)
	for _, a := range acts {
		c.logf("%s", a)
	}
	return c.WriteOutputs(dispatched{Writes: core.WritesOf(input, kv, acts)})
}

// readTick reads what one tick of dispatch decides from: what kv holds,
// the folders, the runs that the claims name, then the issues.
func readTick(ctx context.Context, cfg *config.Config, tr tracker.Tracker, root, work string, kv map[string]jsontext.Value) (core.Input, error) {
	in := core.Input{Config: cfg, Memory: core.ReadMemory(kv), Now: time.Now().UTC(), Run: os.Getenv("OPSTRUSS_RUN"),
		Documents: func(issue string) map[string]bool { return core.Documents(root, issue) }}
	var err error
	if in.Folders, err = core.IssueFolders(work, cfg.Tracker.Team); err != nil {
		return in, err
	}
	for _, cl := range in.Claims {
		if cl.Run == "" {
			continue
		}
		if in.Runs, err = runStates(ctx, root); err != nil {
			return in, err
		}
		break
	}
	for issue, cl := range in.Claims {
		// A run that ended while it finished its stage kept why.
		if cl.Cut == "" && in.Runs[cl.Run] == core.RunDead {
			if e, ok := endingOf(workspace.Dirs{Root: root, Work: work}, issue, cl.Run); ok {
				cl.Cut = e.text()
				in.Claims[issue] = cl
			}
		}
	}
	in.Issues, err = tr.Issues(ctx, in.Kept())
	return in, err
}

// logf writes a line to the log of the run.
func (c *Call) logf(format string, args ...any) {
	if c.Log != nil {
		_, _ = fmt.Fprintf(c.Log, format+"\n", args...)
	}
}
