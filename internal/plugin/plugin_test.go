package plugin

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/version"
	"github.com/opstruss/flow/internal/yaml"
)

// TestMain keeps the tests on this machine: a test that sets no fake of a
// service up calls one that is not there.
func TestMain(m *testing.M) {
	linearURL = "http://127.0.0.1:9/graphql"
	os.Exit(m.Run())
}

// inputs writes $OPSTRUSS_INPUTS with the config of the test of config.
func inputs(t *testing.T, extra map[string]any) {
	t.Helper()
	b, err := os.ReadFile("../config/testdata/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	n, err := yaml.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	in := map[string]any{"config": n.Value()}
	for k, v := range extra {
		in[k] = v
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "inputs.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPSTRUSS_INPUTS", path)
}

// call runs Main, and gives the exit code that the command line gives it.
func call(args ...string) (int, string) {
	var log bytes.Buffer
	err := Main(args, &log)
	var ue *UsageError
	switch {
	case err == nil:
		return 0, log.String()
	case errors.As(err, &ue):
		return 2, log.String() + err.Error()
	}
	return 1, log.String() + err.Error()
}

func TestVersionMismatch(t *testing.T) {
	inputs(t, nil)
	code, out := call("--catalog", "0.0.0", "tracker", "plan")
	if code != 1 || !strings.Contains(out, "the catalog of OpsTruss Flow is 0.0.0 and opstruss-flow is "+version.Version) {
		t.Errorf("%d %q", code, out)
	}
}

func TestUnknownTask(t *testing.T) {
	inputs(t, nil)
	if code, out := call("--catalog", version.Version, "tracker", "destroy"); code != 1 || !strings.Contains(out, "no task tracker.destroy") {
		t.Errorf("%d %q", code, out)
	}
	if code, out := call("tracker", "plan"); code != 2 || !strings.Contains(out, "--catalog <version>") {
		t.Errorf("without --catalog: %d %q", code, out)
	}
}

func TestConfigError(t *testing.T) {
	inputs(t, map[string]any{"config": map[string]any{"version": 1, "tracker": map[string]any{"kind": "linear", "team": "ENG", "x": 1}}})
	code, out := call("--catalog", version.Version, "tracker", "plan")
	if code != 1 || !strings.Contains(out, `opstruss-flow.yaml: tracker.x: unknown key "x"`) {
		t.Errorf("%d %q", code, out)
	}
}

func TestNotBuilt(t *testing.T) {
	inputs(t, nil)
	code, out := call("--catalog", version.Version, "core", "builtin")
	if code != 1 || !strings.Contains(out, "core.builtin is not built in opstruss-flow") {
		t.Errorf("%d %q", code, out)
	}
}
