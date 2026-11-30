package plugin

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/opstruss/flow/internal/childenv"
	"github.com/opstruss/flow/internal/core"
)

// runStates asks opstruss for the runs of the stack, which the project of
// the workspace at root keeps. A run that the stack does not keep any more
// is not among them.
func runStates(ctx context.Context, root string) (map[string]core.RunState, error) {
	stack := os.Getenv("OPSTRUSS_STACK")
	if stack == "" {
		return nil, errors.New("no $OPSTRUSS_STACK: opstruss runs this task")
	}
	cmd := exec.CommandContext(ctx, "opstruss", "-C", root, "--stack", stack, "runs", "--limit", "0", "--json")
	cmd.Env = childenv.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("opstruss runs: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var list struct {
		Runs []struct {
			Run    string `json:"run"`
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &list); err != nil {
		return nil, fmt.Errorf("opstruss runs: %w", err)
	}
	states := map[string]core.RunState{}
	for _, r := range list.Runs {
		switch {
		case r.Status == "running":
			states[r.Run] = core.RunAlive
		case r.Reason == "interrupted" || r.Reason == "signal":
			// The daemon was killed, or stopped.
			states[r.Run] = core.RunCut
		case r.Reason == "requested":
			states[r.Run] = core.RunCancelled
		default:
			states[r.Run] = core.RunDead
		}
	}
	return states, nil
}
