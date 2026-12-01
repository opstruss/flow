package plugin

import (
	"cmp"
	"context"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/setup"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/tracker/linear"
)

// lookTracker finds out what the team of the workspace lacks: the states of
// the file, and the labels flow, type, and profile.
func lookTracker(ctx context.Context, c *Call) (*setup.Plan, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	var last tracker.Applied
	if err := c.last(&last); err != nil {
		return nil, err
	}
	client, err := c.linear(cfg, cmp.Or(cfg.Tracker.SetupIdentity, cfg.Tracker.Identity))
	if err != nil {
		return nil, err
	}
	p, err := (&linear.Setup{Client: client, Config: cfg}).Plan(ctx, last)
	if err != nil {
		return nil, err
	}
	apply := p.Apply
	p.Apply = func(ctx context.Context, tell func(setup.Change)) (any, error) {
		out, err := apply(ctx, tell)
		if err != nil {
			return nil, err
		}
		applied := out.(tracker.Applied)
		applied.Digest = cfg.Digest(config.UnitTracker, "")
		return applied, nil
	}
	return p, nil
}
