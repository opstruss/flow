package version

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/opstruss/flow/internal/yaml"
)

// TestCatalog checks that every manifest of the catalog calls the binary
// with the version of this tree, and that the files of the catalog read
// as YAML.
func TestCatalog(t *testing.T) {
	files, err := filepath.Glob("../../plugins/*/opstruss.plugin.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no manifests: %v", err)
	}
	call := regexp.MustCompile(`run: \[opstruss-flow, plugin, --catalog, ([^,\]]+),`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := yaml.Parse(b); err != nil {
			t.Errorf("%s: %v", f, err)
		}
		calls := call.FindAllSubmatch(b, -1)
		if len(calls) == 0 {
			t.Errorf("%s calls no task of opstruss-flow", f)
		}
		for _, c := range calls {
			if string(c[1]) != Version {
				t.Errorf("%s calls with --catalog %s; the version is %s", f, c[1], Version)
			}
		}
	}
	for _, f := range []string{"../../opstruss.catalog.yaml", "../../components/delivery/opstruss.yaml"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := yaml.Parse(b); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestCheck(t *testing.T) {
	if err := Check(Version); err != nil {
		t.Errorf("Check(%s): %v", Version, err)
	}
	if err := Check("0.0.0"); err == nil {
		t.Error("Check of another version succeeded")
	}
}
