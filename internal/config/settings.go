package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Resolved are the settings that a stage runs with for an issue.
type Resolved struct {
	// Agent is the name of the agent in agents, and Kind its kind, which
	// the runner starts.
	Agent  string `json:"agent"`
	Kind   string `json:"kind"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// Resolve gives the settings of the block of a stage for an issue with the
// profile, or with none for "". The profile wins over defaults. The agent
// comes first: when the profile picks another agent than defaults, a model
// or an effort that the profile does not write comes from the agent.
func (c *Config) Resolve(block, profile string) (Resolved, error) {
	d := c.Defaults.Settings[block]
	var p *Settings
	if profile != "" {
		prof, ok := c.Profiles[profile]
		if !ok {
			return Resolved{}, fmt.Errorf("no profile %q", profile)
		}
		p = prof[block]
	}
	if d == nil {
		d = &Settings{}
	}
	if p == nil {
		p = &Settings{}
	}
	name := p.Agent
	if name == "" {
		name = d.Agent
	}
	if name == "" {
		return Resolved{}, fmt.Errorf("no agent; write defaults.%s.agent", block)
	}
	a, ok := c.Agents[name]
	if !ok {
		return Resolved{}, fmt.Errorf("no agent %q", name)
	}
	r := Resolved{Agent: name, Kind: a.Kind, Model: p.Model, Effort: p.Effort}
	other := p.Agent != "" && p.Agent != d.Agent
	if r.Model == "" && !other {
		r.Model = d.Model
	}
	if r.Model == "" {
		r.Model = a.Model
	}
	if r.Effort == "" && !other {
		r.Effort = d.Effort
	}
	if r.Effort == "" {
		r.Effort = a.Effort
	}
	return r, nil
}

// IdentityFor gives the identity that does what f names for an issue with
// the profile: author from dev, reviewer from review, or merger from merge.
// It is "" when none is written.
func (c *Config) IdentityFor(f, profile string) string {
	block := identityBlocks[f]
	get := func(s *Settings) string {
		if s == nil {
			return ""
		}
		switch f {
		case "author":
			return s.Author
		case "reviewer":
			return s.Reviewer
		case "merger":
			return s.Merger
		}
		return ""
	}
	if profile != "" {
		if v := get(c.Profiles[profile][block]); v != "" {
			return v
		}
	}
	return get(c.Defaults.Settings[block])
}

// Acts are the acts that an identity does, without a profile or with one:
// author, reviewer, and merger.
func (c *Config) Acts(identity string) []string {
	var acts []string
	for _, f := range []string{"author", "reviewer", "merger"} {
		does := c.IdentityFor(f, "") == identity
		for prof := range c.Profiles {
			does = does || c.IdentityFor(f, prof) == identity
		}
		if does {
			acts = append(acts, f)
		}
	}
	return acts
}

// MergeMethod is how a pull request of the repository is merged.
func (r *Repo) MergeMethod() string {
	if r.Merge == "" {
		return "squash"
	}
	return r.Merge
}

// WorkDir is the folder of the clones, worktrees, and role folders of the
// workspace at root, whose OpsTruss project is named project:
// flow.work_dir, or $XDG_STATE_HOME/opstruss-flow/<project>, with
// ~/.local/state for $XDG_STATE_HOME, and ~/Library/Application Support on
// macOS. It must be outside the workspace, so that the agents there do not
// read the AGENTS.md of the workspace.
func (c *Config) WorkDir(root, project, goos string) (string, error) {
	home := os.Getenv("HOME")
	dir := c.Flow.WorkDir
	switch {
	case strings.HasPrefix(dir, "~/"):
		dir = filepath.Join(home, dir[2:])
	case dir != "":
	case goos == "darwin":
		dir = filepath.Join(home, "Library", "Application Support", "opstruss-flow", project)
	case os.Getenv("XDG_STATE_HOME") != "":
		dir = filepath.Join(os.Getenv("XDG_STATE_HOME"), "opstruss-flow", project)
	default:
		dir = filepath.Join(home, ".local", "state", "opstruss-flow", project)
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("work_dir %q is not an absolute path", dir)
	}
	if rel, err := filepath.Rel(root, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("work_dir %s is inside the workspace %s; the agents there would read its AGENTS.md", dir, root)
	}
	return filepath.Clean(dir), nil
}
