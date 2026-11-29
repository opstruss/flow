// Package plugin runs the tasks of the plugins of the catalog. Each
// manifest calls opstruss-flow plugin --catalog <version> <plugin> <task>,
// with the inputs of the task in $OPSTRUSS_INPUTS, and the task writes its
// outputs to $OPSTRUSS_OUTPUT as one JSON object: OpsTruss acts, and the
// binary decides.
package plugin

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/version"
)

// Call is one call of a task of a plugin.
type Call struct {
	Plugin, Task string
	// Inputs are the inputs of the task, each as JSON.
	Inputs map[string]jsontext.Value
	// Output is the file of outputs, $OPSTRUSS_OUTPUT.
	Output string
	// Plan is the file of the plan of a unit, $OPSTRUSS_PLAN.
	Plan string
	// Log gets what the task writes to the log of the run.
	Log io.Writer
}

// Config reads the input config, opstruss-flow.yaml as OpsTruss gives it.
func (c *Call) Config() (*config.Config, error) {
	raw, ok := c.Inputs["config"]
	if !ok {
		return nil, errors.New("the task got no config")
	}
	cfg, err := config.Load([]byte(raw))
	if err != nil {
		return nil, fmt.Errorf("opstruss-flow.yaml: %w", err)
	}
	return cfg, nil
}

// WriteOutputs writes the outputs of the task.
func (c *Call) WriteOutputs(v any) error {
	if c.Output == "" {
		return errors.New("no $OPSTRUSS_OUTPUT to write the outputs to")
	}
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return err
	}
	return os.WriteFile(c.Output, b, 0o600)
}

type task func(c *Call) error

// tasks are the tasks of each plugin. A task that a later version of
// OpsTruss Flow brings fails with what is missing, rather than doing
// nothing.
var tasks = map[string]map[string]task{
	"core": {
		"dispatch": notBuilt, "begin": notBuilt, "builtin": notBuilt, "finish": notBuilt,
		"step": notBuilt, "check": notBuilt, "tasks-left": notBuilt, "git": notBuilt,
	},
	"tracker":  {"plan": notBuilt, "up": notBuilt},
	"repo":     {"plan": notBuilt, "up": notBuilt},
	"identity": {"plan": notBuilt, "up": notBuilt},
	"skill":    {"plan": notBuilt, "up": notBuilt},
}

func notBuilt(c *Call) error {
	if _, err := c.Config(); err != nil {
		return err
	}
	return fmt.Errorf("%s.%s is not built in opstruss-flow %s yet", c.Plugin, c.Task, version.Version)
}

// UsageError is a call that is not the call of a manifest.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

// Main runs a task of a plugin, with the arguments after plugin. What the
// task writes to the log of the run goes to log.
func Main(args []string, log io.Writer) error {
	fs := flag.NewFlagSet("plugin", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	catalog := fs.String("catalog", "", "the version of the catalog that calls")
	if err := fs.Parse(args); err != nil || *catalog == "" || fs.NArg() != 2 {
		return &UsageError{"opstruss-flow plugin is called by the manifests of the catalog of OpsTruss Flow, as\n" +
			"  opstruss-flow plugin --catalog <version> <plugin> <task>"}
	}
	if err := version.Check(*catalog); err != nil {
		return fmt.Errorf("opstruss-flow: %w", err)
	}
	plugin, name := fs.Arg(0), fs.Arg(1)
	t, ok := tasks[plugin][name]
	if !ok {
		return fmt.Errorf("opstruss-flow: no task %s.%s; the plugins have: %s", plugin, name, known())
	}
	c := &Call{Plugin: plugin, Task: name, Output: os.Getenv("OPSTRUSS_OUTPUT"), Plan: os.Getenv("OPSTRUSS_PLAN"), Log: log}
	if err := readInputs(c); err != nil {
		return fmt.Errorf("opstruss-flow: %w", err)
	}
	return t(c)
}

// readInputs reads $OPSTRUSS_INPUTS, which holds every input in its own
// type, also those over the size of a variable.
func readInputs(c *Call) error {
	path := os.Getenv("OPSTRUSS_INPUTS")
	if path == "" {
		return errors.New("no $OPSTRUSS_INPUTS: opstruss runs this task")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &c.Inputs)
}

func known() string {
	var all []string
	for p, ts := range tasks {
		for t := range ts {
			all = append(all, p+"."+t)
		}
	}
	sort.Strings(all)
	return strings.Join(all, ", ")
}
