package plugin

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/opstruss/flow/internal/setup"
)

// The tasks of the setup units, which opstruss plan and opstruss up run.
func init() {
	for plugin, look := range map[string]look{
		"tracker":  lookTracker,
		"repo":     lookRepo,
		"identity": lookIdentity,
		"skill":    lookSkill,
	} {
		tasks[plugin] = map[string]task{
			"plan": func(c *Call) error { return c.plan(look) },
			"up":   func(c *Call) error { return c.up(look) },
		}
	}
}

// look finds out what up of a unit changes. It changes nothing.
type look func(ctx context.Context, c *Call) (*setup.Plan, error)

// plan writes the plan of a unit to $OPSTRUSS_PLAN. It is exact: up makes the
// changes of the same digest, or none.
func (c *Call) plan(look look) error {
	ctx, stop := cancellable()
	defer stop()
	p, err := look(ctx, c)
	if err != nil {
		return err
	}
	for _, n := range p.Notes {
		c.logf("%s", n)
	}
	changes := []map[string]string{}
	for _, ch := range p.Changes {
		changes = append(changes, map[string]string{"action": ch.Action, "resource": ch.Resource})
	}
	digest, err := p.Digest()
	if err != nil {
		return err
	}
	if c.Plan == "" {
		return errors.New("no $OPSTRUSS_PLAN to write the plan to")
	}
	b, err := json.Marshal(map[string]any{"changes": changes, "outputs": []string{}, "digest": digest, "exact": true}, json.Deterministic(true))
	if err != nil {
		return err
	}
	return os.WriteFile(c.Plan, b, 0o600)
}

// up makes the changes that were planned, and writes the outputs of the
// unit.
func (c *Call) up(look look) error {
	ctx, stop := cancellable()
	defer stop()
	p, err := look(ctx, c)
	if err != nil {
		return err
	}
	digest, err := p.Digest()
	if err != nil {
		return err
	}
	if want := os.Getenv("OPSTRUSS_DIGEST"); want != "" && want != digest {
		return errors.New("what there is to change is not what was planned any more; run opstruss up again")
	}
	out, err := p.Apply(ctx, func(ch setup.Change) { c.logf("%s", ch) })
	if err != nil {
		return err
	}
	if path := os.Getenv("OPSTRUSS_RESULT"); path != "" {
		if err := os.WriteFile(path, fmt.Appendf(nil, `{"changed": %t}`, len(p.Changes) > 0), 0o600); err != nil {
			return err
		}
	}
	return c.WriteOutputs(out)
}

// last reads the outputs of the last up of the unit into v, which stays as
// it is for a unit that is new.
func (c *Call) last(v any) error {
	path := os.Getenv("OPSTRUSS_STATE")
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state struct {
		Outputs jsontext.Value `json:"outputs"`
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return fmt.Errorf("$OPSTRUSS_STATE: %w", err)
	}
	if len(state.Outputs) == 0 || string(state.Outputs) == "null" {
		return nil
	}
	if err := json.Unmarshal(state.Outputs, v); err != nil {
		return fmt.Errorf("$OPSTRUSS_STATE: %w", err)
	}
	return nil
}
