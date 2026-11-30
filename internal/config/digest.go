package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"maps"
	"slices"
)

// The setup units of the component, each of which applies a part of the
// file at opstruss up.
const (
	UnitTracker  = "tracker"
	UnitRepo     = "repo"
	UnitIdentity = "identity"
	UnitSkill    = "skill"
)

// Digest is the digest of what a setup unit applies of the file: of the
// whole file for tracker and skill, and of the repository or the identity
// with the name for repo and identity. A unit keeps the digest of what it
// applied, so a run, which reads the file as it is now, can tell whether
// opstruss up came after its last change. What the unit does not apply, as
// check of a repository, is not part of it.
func (c *Config) Digest(unit, name string) string {
	var part any
	switch unit {
	case UnitTracker:
		part = map[string]any{
			"tracker":  map[string]string{"kind": c.Tracker.Kind, "team": c.Tracker.Team, "project": c.Tracker.Project},
			"label":    c.Flow.Label,
			"states":   c.States,
			"types":    slices.Sorted(maps.Keys(c.Types)),
			"profiles": slices.Sorted(maps.Keys(c.Profiles)),
		}
	case UnitRepo:
		r := c.Repos[name]
		if r == nil {
			return ""
		}
		// The same repository over HTTPS and SSH is the same clone.
		owner, repo, _ := ParseRepoURL(r.URL)
		part = map[string]string{"owner": owner, "repo": repo, "base": r.Base, "path": r.Path, "pr_template": r.PRTemplate}
	case UnitIdentity:
		id := c.Identities[name]
		if id == nil {
			return ""
		}
		part = id
	case UnitSkill:
		kinds := map[string]bool{}
		for _, a := range c.Agents {
			kinds[a.Kind] = true
		}
		part = map[string]any{"agents": slices.Sorted(maps.Keys(kinds))}
	default:
		return ""
	}
	b, err := json.Marshal(part, json.Deterministic(true))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}
