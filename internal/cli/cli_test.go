package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/version"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// repoRoot is the clone that the tests run in, a catalog for --dev.
const repoRoot = "../.."

func TestVersion(t *testing.T) {
	code, out, _ := run(t, "version")
	if code != 0 || !strings.Contains(out, "opstruss-flow "+version.Version) {
		t.Errorf("%d %q", code, out)
	}
	code, out, _ = run(t, "version", "--json")
	if code != 0 || !strings.Contains(out, `"version":"`+version.Version+`"`) {
		t.Errorf("%d %q", code, out)
	}
}

func TestUsage(t *testing.T) {
	if code, _, errOut := run(t); code != exitUsage || !strings.Contains(errOut, "Commands:") {
		t.Errorf("no arguments: %d %q", code, errOut)
	}
	if code, _, errOut := run(t, "frobnicate"); code != exitUsage || !strings.Contains(errOut, `unknown command "frobnicate"`) {
		t.Errorf("unknown command: %d %q", code, errOut)
	}
	if code, out, _ := run(t, "--help"); code != 0 || strings.Contains(out, "plugin") {
		t.Errorf("help shows plugin, which only the manifests call: %q", out)
	}
}

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Product")
	code, out, errOut := run(t, "init", dir, "--team", "ENG", "--repo", "app=https://github.com/acme/app.git", "--dev", repoRoot)
	if code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	for _, f := range []string{"opstruss.yaml", "opstruss-flow.yaml", "AGENTS.md", "CLAUDE.md", ".gitignore", "workflows/dev-chore.yaml"} {
		if !strings.Contains(out, "wrote  "+f+"\n") {
			t.Errorf("init did not write %s:\n%s", f, out)
		}
	}
	ws, _ := os.ReadFile(filepath.Join(dir, "opstruss.yaml"))
	for _, want := range []string{"name: my-product\n", "flow: ../../../", "listen: 127.0.0.1:8765", "${{ fromYAML(file('opstruss-flow.yaml')) }}"} {
		if !strings.Contains(string(ws), want) {
			t.Errorf("opstruss.yaml lacks %q:\n%s", want, ws)
		}
	}
	if code, out, _ := run(t, "validate", "-C", dir); code != 0 || out != "opstruss-flow.yaml: valid\n" {
		t.Errorf("validate: %d %s", code, out)
	}
	// A second init keeps every file.
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ = run(t, "init", dir, "--dev", repoRoot)
	if code != 0 || strings.Contains(out, "wrote") || !strings.Contains(out, "kept   AGENTS.md") {
		t.Errorf("second init: %d %s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md")); string(b) != "mine\n" {
		t.Errorf("init wrote over AGENTS.md: %q", b)
	}
}

// TestInitExamples leaves what no flag gives as examples, which validate
// refuses until they are filled in.
func TestInitExamples(t *testing.T) {
	dir := t.TempDir()
	if code, out, errOut := run(t, "init", dir, "--dev", repoRoot); code != 0 {
		t.Fatalf("init: %s %s", out, errOut)
	}
	cfg, _ := os.ReadFile(filepath.Join(dir, "opstruss-flow.yaml"))
	line := strings.Count(string(cfg[:bytes.Index(cfg, []byte("team: <TEAM>"))]), "\n") + 1
	code, out, _ := run(t, "validate", "-C", dir)
	if code != exitFailure {
		t.Fatalf("validate: %d", code)
	}
	for _, want := range []string{
		fmt.Sprintf("opstruss-flow.yaml:%d: tracker.team: <TEAM> is the example that init wrote", line),
		"repos.app.url: https://github.com/<owner>/<repo>.git is the example that init wrote",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("validate does not say %q:\n%s", want, out)
		}
	}
	code, out, _ = run(t, "validate", "-C", dir, "--json")
	if code != exitFailure || !strings.Contains(out, `"valid":false`) || !strings.Contains(out, fmt.Sprintf(`"path":"tracker.team","line":%d`, line)) {
		t.Errorf("validate --json: %d %s", code, out)
	}
}

func TestInitFlags(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"--team", "eng"}, "not the key of a team"},
		{[]string{"--repo", "app"}, "not name=url"},
		{[]string{"--repo", "app=https://gitlab.com/a/b"}, "not a repository on GitHub"},
		{[]string{"--repo", "a=https://github.com/a/b", "--repo", "a=https://github.com/a/c"}, "a twice"},
		{[]string{"--dev", dir}, "not a clone of OpsTruss Flow"},
	} {
		code, _, errOut := run(t, append([]string{"init", dir}, c.args...)...)
		if code != exitFailure || !strings.Contains(errOut, c.msg) {
			t.Errorf("%v: %d %q, want %q", c.args, code, errOut, c.msg)
		}
	}
	if !version.Released() {
		code, _, errOut := run(t, "init", dir)
		if code != exitFailure || !strings.Contains(errOut, "development build") {
			t.Errorf("init of a development build without --dev: %d %q", code, errOut)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("init that failed wrote %d files", len(entries))
	}
}

func TestValidateMissing(t *testing.T) {
	code, _, errOut := run(t, "validate", "-C", t.TempDir())
	if code != exitFailure || !strings.Contains(errOut, "opstruss-flow init makes a workspace") {
		t.Errorf("%d %q", code, errOut)
	}
}
