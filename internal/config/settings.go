package config

import "fmt"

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

// MergeMethod is how a pull request of the repository is merged.
func (r *Repo) MergeMethod() string {
	if r.Merge == "" {
		return "squash"
	}
	return r.Merge
}
