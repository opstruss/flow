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
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("init that failed wrote %d files", len(entries))
	}
}

// The binary brings its catalog, which upgrade writes anew.
func TestCatalog(t *testing.T) {
	dir := t.TempDir()
	core := filepath.Join(dir, ".opstruss-flow", "plugins", "core", "opstruss.plugin.yaml")
	read := func(file string) string {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if code, _, errOut := run(t, "upgrade", "-C", dir); code != exitFailure || !strings.Contains(errOut, "no .opstruss-flow/ here, which opstruss-flow init writes") {
		t.Errorf("upgrade of a folder that is no workspace: %d %s", code, errOut)
	}
	code, out, errOut := run(t, "init", dir, "--team", "ENG", "--repo", "app=https://github.com/acme/app.git")
	if code != 0 || !strings.Contains(out, "wrote  .opstruss-flow/, the catalog of opstruss-flow "+version.Version+"\n") {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	if ws := read(filepath.Join(dir, "opstruss.yaml")); !strings.Contains(ws, "  flow: ./.opstruss-flow ") {
		t.Errorf("opstruss.yaml: %s", ws)
	}
	// It is the catalog of this tree, whole.
	n := 0
	for _, root := range []string{"opstruss.catalog.yaml", "components", "plugins"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, root), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(repoRoot, path)
			if read(path) != read(filepath.Join(dir, ".opstruss-flow", rel)) {
				t.Errorf("%s is another", rel)
			}
			n++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 9 {
		t.Errorf("%d files", n)
	}
	if text := read(filepath.Join(dir, ".opstruss-flow", "README.md")); !strings.Contains(text, "OpsTruss Flow "+version.Version) {
		t.Errorf("README.md: %s", text)
	}
	if code, out, _ := run(t, "upgrade", "-C", dir); code != 0 || out != "kept   .opstruss-flow/, the catalog of opstruss-flow "+version.Version+"\n" {
		t.Errorf("upgrade to the same version: %d %s", code, out)
	}

	// What a person changed there is told by init, and lost by upgrade.
	if err := os.WriteFile(filepath.Join(dir, ".opstruss-flow", "opstruss.catalog.yaml"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := run(t, "init", dir); code != 0 || !strings.Contains(out, "kept   .opstruss-flow/\n       it is not as opstruss-flow "+version.Version+" writes it: opstruss-flow upgrade writes it anew\n") {
		t.Errorf("init: %d %s", code, out)
	}
	if code, out, _ := run(t, "validate", "-C", dir); code != 0 {
		t.Errorf("validate: %d %s", code, out)
	}

	// Another version is refused.
	if err := os.WriteFile(core, []byte(strings.ReplaceAll(read(core), "--catalog, "+version.Version, "--catalog, 0.0.0")), 0o644); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(dir, ".opstruss-flow", "plugins", "gone", "opstruss.plugin.yaml")
	if err := os.MkdirAll(filepath.Dir(stray), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	other := "it is of 0.0.0, and this is opstruss-flow " + version.Version + ": opstruss-flow upgrade writes it anew"
	if code, out, _ := run(t, "validate", "-C", dir); code != exitFailure || out != "opstruss-flow.yaml: valid\n.opstruss-flow: "+other+"\n" {
		t.Errorf("validate: %d %s", code, out)
	}
	if code, out, _ := run(t, "validate", "-C", dir, "--json"); code != exitFailure || !strings.Contains(out, `"valid":false`) || !strings.Contains(out, `"path":".opstruss-flow","message":"`+other) {
		t.Errorf("validate --json: %d %s", code, out)
	}
	if code, out, _ := run(t, "upgrade", "-C", dir); code != 0 || !strings.Contains(out, "wrote  .opstruss-flow/, the catalog of opstruss-flow "+version.Version+", in place of 0.0.0\n") ||
		!strings.Contains(out, "opstruss up -d") {
		t.Errorf("upgrade: %d %s", code, out)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Errorf("a file of the catalog before: %v", err)
	}
	for _, d := range []string{".opstruss-flow.new", ".opstruss-flow.old"} {
		if _, err := os.Stat(filepath.Join(dir, d)); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", d, err)
		}
	}
	if code, out, _ := run(t, "validate", "-C", dir); code != 0 {
		t.Errorf("validate after upgrade: %d %s", code, out)
	}

	// A workspace that uses a clone has no copy.
	dev := t.TempDir()
	for range 2 {
		if code, out, _ := run(t, "init", dev, "--dev", repoRoot); code != 0 || strings.Contains(out, ".opstruss-flow/") {
			t.Errorf("init --dev: %d %s", code, out)
		}
	}
	if code, out, _ := run(t, "init", dev); code != 0 || strings.Contains(out, ".opstruss-flow/") {
		t.Errorf("init of a workspace that uses a clone: %d %s", code, out)
	}
}

func TestValidateMissing(t *testing.T) {
	code, _, errOut := run(t, "validate", "-C", t.TempDir())
	if code != exitFailure || !strings.Contains(errOut, "opstruss-flow init makes a workspace") {
		t.Errorf("%d %q", code, errOut)
	}
}
