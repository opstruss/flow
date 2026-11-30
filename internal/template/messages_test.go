package template

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMessage(t *testing.T) {
	root := t.TempDir()
	got, err := Message(root, "stop", map[string]string{"stage": "dev", "reason": "a step failed with {{run}}", "label": "flow:run", "run": "20261130T100000Z-aaaa"})
	want := "**OpsTruss Flow stopped** in the stage dev: a step failed with {{run}}\n\n" +
		"Set the label `flow:run` on this issue again, and the stage goes on from where it stopped.\n\n" +
		"- Run: `20261130T100000Z-aaaa`\n"
	if err != nil || got != want {
		t.Errorf("got %q, %v\nwant %q", got, err, want)
	}
	// Lines without a value go, and what they leave is one blank line.
	got, err = Message(root, "status", map[string]string{"state": "blocked", "blockers": "ENG-2, ENG-3"})
	if want := "**OpsTruss Flow**: blocked\n\n- Blocked by: ENG-2, ENG-3\n"; err != nil || got != want {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := Message(root, "status", map[string]string{"reason": "x"}); err == nil || !strings.Contains(err.Error(), "no variable reason") {
		t.Errorf("got %v", err)
	}
	if _, err := Message(root, "merge", nil); err == nil {
		t.Error("a message that is not there")
	}
	// The workspace has its own.
	write := func(text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, "templates"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "templates", "note.md"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Tahap {{ stage }}\n\n\n\n{{text}}\n")
	if got, err = Message(root, "note", map[string]string{"stage": "dev", "text": "x"}); err != nil || got != "Tahap dev\n\nx\n" {
		t.Errorf("got %q, %v", got, err)
	}
	write("{{stage}} {{reason}}\n")
	if _, err = Message(root, "note", nil); err == nil || !strings.Contains(err.Error(), "templates/note.md: {{reason}} is not a variable") {
		t.Errorf("got %v", err)
	}
}

// TestPublished fills what is published, which holds no word on the flow.
func TestPublished(t *testing.T) {
	for _, c := range []struct {
		name string
		vars map[string]string
		want string
	}{
		{"commit", map[string]string{"title": "fix: it", "prefix": "fix", "subject": "it", "body": "why\n\nand how"}, "fix: it\n\nwhy\n\nand how\n"},
		{"commit", map[string]string{"title": "fix: it"}, "fix: it\n"},
		{"pr", map[string]string{"title": "fix: it", "body": "## What\n\nit"}, "## What\n\nit\n"},
		{"review", map[string]string{"body": "Fine.", "findings": "- `a.go`: x"}, "Fine.\n\n- `a.go`: x\n"},
		{"review", nil, "\n"},
	} {
		if got, err := Message(t.TempDir(), c.name, c.vars); err != nil || got != c.want {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
	}
}

// TestBuiltinMessages checks that each message has a file that names its
// variables.
func TestBuiltinMessages(t *testing.T) {
	files, err := fs.Glob(messageFS, "messages/*.md")
	if err != nil || len(files) != len(messageVars) {
		t.Fatalf("%v, %v", files, err)
	}
	for _, name := range slices.Sorted(maps.Keys(messageVars)) {
		vars := map[string]string{}
		for _, v := range messageVars[name] {
			vars[v] = "<" + v + ">"
		}
		got, err := Message(t.TempDir(), name, vars)
		if err != nil {
			t.Error(err)
		}
		// Those that are there for the files of a workspace only.
		unused := map[string][]string{"commit": {"prefix", "subject"}, "pr": {"title"}}[name]
		for k, v := range vars {
			if !strings.Contains(got, v) && !slices.Contains(unused, k) {
				t.Errorf("%s leaves %s out: %q", name, v, got)
			}
		}
	}
}
