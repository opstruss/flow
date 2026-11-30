package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	g := Git{Dir: dir}
	run := func(args ...string) string {
		t.Helper()
		out, err := g.Run(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	write := func(name, text string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		run("add", "-A")
		run("-c", "user.name=a", "-c", "user.email=a@example.invalid", "commit", "--quiet", "--allow-empty", "-m", "x")
		return run("rev-parse", "HEAD")
	}
	run("init", "--quiet")
	lines := func(from, to int) string {
		var b strings.Builder
		for i := from; i <= to; i++ {
			b.WriteString("line " + strings.Repeat("x", i) + "\n")
		}
		return b.String()
	}
	write("a.txt", lines(1, 20))
	write("moved.txt", lines(30, 60))
	write("gone.txt", "gone\n-- still\n")
	write("odd \"name\"\t.txt", "odd\n")
	write("none.txt", "no newline")
	write("bin", "a\x00b")
	one := commit()
	write("a.txt", lines(1, 3)+"diff --git a/x b/x\n@@ -1 +1 @@\n"+lines(5, 20))
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	run("mv", "moved.txt", "sub.txt")
	write("sub.txt", lines(30, 60)+"more\n")
	write("new/é.txt", "new\n\nlast")
	write("odd \"name\"\t.txt", "even\n")
	write("none.txt", "no newline still")
	write("bin", "a\x00c")
	two := commit()

	files, err := g.Diff(ctx, one, two, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]File{}
	var names []string
	for _, f := range files {
		got[f.Path] = f
		names = append(names, f.Status+" "+f.Path)
	}
	want := []string{"M a.txt", "M bin", "D gone.txt", "A new/é.txt", "M none.txt", "M odd \"name\"\t.txt", "R sub.txt"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %q, want %q", names, want)
	}
	if got["sub.txt"].From != "moved.txt" {
		t.Errorf("moved from %q", got["sub.txt"].From)
	}
	for name, want := range map[string][]Line{
		"a.txt":              {{4, "diff --git a/x b/x"}, {5, "@@ -1 +1 @@"}},
		"new/é.txt":          {{1, "new"}, {2, ""}, {3, "last"}},
		"none.txt":           {{1, "no newline still"}},
		"odd \"name\"\t.txt": {{1, "even"}},
		"sub.txt":            {{32, "more"}},
		"gone.txt":           nil,
		"bin":                nil,
	} {
		if lines := got[name].Added(); !slices.Equal(lines, want) {
			t.Errorf("%s adds %v, want %v", name, lines, want)
		}
	}
	if removed := got["gone.txt"].Removed(); !slices.Equal(removed, []string{"gone", "-- still"}) {
		t.Errorf("gone.txt removes %q", removed)
	}
	a := got["a.txt"]
	for line, shown := range map[int]bool{2: false, 3: true, 4: true, 6: true, 7: false} {
		if a.Shows(line, false) != shown {
			t.Errorf("line %d of a.txt shown: %v", line, !shown)
		}
	}
	for line, shown := range map[int]bool{2: false, 3: true, 5: true, 6: false} {
		if a.Shows(line, true) != shown {
			t.Errorf("line %d of a.txt before shown: %v", line, !shown)
		}
	}
	if none, err := g.Diff(ctx, two, two, 3); err != nil || len(none) != 0 {
		t.Errorf("a diff of nothing: %v, %v", none, err)
	}
}
