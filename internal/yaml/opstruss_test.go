package yaml

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// refused are the cases of errorCases that OpsTruss reads and this package
// refuses on purpose.
var refused = map[string]bool{
	"anchor": true, "tag": true, "merge key": true, "complex key": true,
	"pair in flow sequence": true,
	// OpsTruss reads the first document only.
	"second document": true,
}

// TestAgainstOpsTruss reads each case through the read task of opstruss, as
// fromYAML reads opstruss-flow.yaml, and checks that this package gives the
// same value, or fails where OpsTruss fails. It needs opstruss in PATH.
func TestAgainstOpsTruss(t *testing.T) {
	if testing.Short() {
		t.Skip("runs opstruss for each case")
	}
	bin, err := exec.LookPath("opstruss")
	if err != nil {
		t.Skip("opstruss is not in PATH")
	}
	project := "opstruss: \"1.0\"\nname: yamlcmp\ntasks:\n  parse:\n    inputs:\n      file: {type: string, required: true}\n" +
		"    steps:\n      - id: r\n        read: {path: \"${{ inputs.file }}\", format: yaml}\n" +
		"    outputs:\n      value: {value: \"${{ steps.r.outputs.content }}\"}\n"
	// parse gives the value that OpsTruss reads from src, as JSON, and
	// whether it read it.
	parse := func(t *testing.T, src string) (string, bool) {
		t.Helper()
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "opstruss.yaml"), []byte(project), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "case.yaml"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "-C", dir, "parse", "--file", "case.yaml", "--json")
		cmd.Env = append(os.Environ(), "HOME="+dir)
		out, _ := cmd.Output()
		var last struct {
			ExitCode *int `json:"exit_code"`
			Outputs  struct {
				Value struct {
					Value json.RawMessage `json:"value"`
				} `json:"value"`
			} `json:"outputs"`
		}
		sc := bufio.NewScanner(bytes.NewReader(out))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var ev struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			}
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "run" && ev.Status == "finished" {
				if err := json.Unmarshal(sc.Bytes(), &last); err != nil {
					t.Fatal(err)
				}
			}
		}
		if last.ExitCode == nil {
			t.Fatalf("no end of the run in the output of opstruss:\n%s", out)
		}
		if *last.ExitCode != 0 {
			return "", false
		}
		var v any
		if err := json.Unmarshal(last.Outputs.Value.Value, &v); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		return string(b), true
	}
	for _, c := range parseCases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := parse(t, c.src)
			if !ok {
				t.Fatalf("OpsTruss does not read it")
			}
			if got != c.want {
				t.Errorf("OpsTruss reads %s\n         want %s", got, c.want)
			}
		})
	}
	for _, c := range errorCases {
		t.Run("error/"+c.name, func(t *testing.T) {
			_, ok := parse(t, c.src)
			if ok != refused[c.name] {
				t.Errorf("OpsTruss reads it: %v; refused on purpose: %v", ok, refused[c.name])
			}
		})
	}
}
