package core

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIssueFolders(t *testing.T) {
	work := t.TempDir()
	got, err := IssueFolders(work, "ENG")
	if err != nil || len(got) != 0 {
		t.Errorf("without worktrees: %v, %v", got, err)
	}
	for _, d := range []string{"ENG-1", "ENG-12", "ENGX-3", "OPS-1", "eng-4", ".git", "ENG"} {
		if err := os.MkdirAll(filepath.Join(work, "worktrees", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "worktrees", "ENG-9"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = IssueFolders(work, "ENG")
	if keys := slices.Sorted(maps.Keys(got)); err != nil || !slices.Equal(keys, []string{"ENG-1", "ENG-12"}) {
		t.Errorf("got %v, %v", keys, err)
	}
}

func TestDocuments(t *testing.T) {
	root := t.TempDir()
	if got := Documents(root, "ENG-1"); len(got) != 0 {
		t.Errorf("without specs: %v", got)
	}
	dir := filepath.Join(root, "specs", "ENG-1")
	if err := os.MkdirAll(filepath.Join(dir, "tasks.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"spec.md": "# Spec\n", "plan.md": "", "notes.md": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := slices.Sorted(maps.Keys(Documents(root, "ENG-1"))); !slices.Equal(got, []string{"spec"}) {
		t.Errorf("got %v", got)
	}
}
