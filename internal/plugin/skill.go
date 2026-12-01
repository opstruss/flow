package plugin

import (
	"context"
	"maps"
	"slices"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/setup"
	"github.com/opstruss/flow/internal/skill/speckit"
)

// skillOut are the outputs of the unit skill.
type skillOut struct {
	Digest  string `json:"digest"`
	Version string `json:"version"`
}

// lookSkill finds out what the workspace lacks of spec-kit, for the kinds of
// agents in the file.
func lookSkill(_ context.Context, c *Call) (*setup.Plan, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	var last skillOut
	if err := c.last(&last); err != nil {
		return nil, err
	}
	var s speckit.Project
	if err := c.input("root", &s.Root); err != nil {
		return nil, err
	}
	of := map[string]bool{}
	for _, a := range cfg.Agents {
		of[a.Kind] = true
	}
	kinds := slices.Sorted(maps.Keys(of))
	steps, err := s.Plan(kinds)
	if err != nil {
		return nil, err
	}
	version, err := s.Version()
	if err != nil {
		return nil, err
	}
	p := &setup.Plan{}
	for _, st := range steps {
		p.Changes = append(p.Changes, st.Change)
	}
	if last.Digest != "" && last.Version != version && len(steps) == 0 {
		p.Changes = append(p.Changes, setup.Change{Action: setup.Update, Resource: "version: " + version, To: version})
	}
	p.Apply = func(ctx context.Context, tell func(setup.Change)) (any, error) {
		for i, ch := range p.Changes {
			tell(ch)
			if i >= len(steps) {
				continue
			}
			if err := s.Run(ctx, steps[i]); err != nil {
				return nil, err
			}
		}
		if err := s.Check(kinds); err != nil {
			return nil, err
		}
		version, err := s.Version()
		return skillOut{Digest: cfg.Digest(config.UnitSkill, ""), Version: version}, err
	}
	return p, nil
}
