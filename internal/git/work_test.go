package git

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var bot = User{Name: "Bot", Email: "bot@example.invalid"}

// worktree is a clone of the remote, with a worktree of it.
func worktree(t *testing.T) (url, person string, clone, w Git) {
	t.Helper()
	url, person = remote(t)
	dir := t.TempDir()
	clone, w = Git{Dir: filepath.Join(dir, "clone")}, Git{Dir: filepath.Join(dir, "work")}
	if err := Clone(ctx, clone.Dir, url, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := clone.Worktree(ctx, w.Dir, "main"); err != nil {
		t.Fatal(err)
	}
	return url, person, clone, w
}

func write(t *testing.T, dir, file, text string) {
	t.Helper()
	p := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func status(t *testing.T, g Git) string {
	t.Helper()
	st, err := g.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(st.Status)
}

// What an agent left becomes one commit on a branch, whatever it did in git.
func TestSnapshotAndPoint(t *testing.T) {
	url, _, clone, w := worktree(t)
	base := must(t, w.Dir, "rev-parse", "HEAD")
	write(t, w.Dir, "a.txt", "two\n")
	write(t, w.Dir, "new/b.txt", "b\n")
	must(t, w.Dir, "add", "a.txt")
	must(t, w.Dir, "commit", "--quiet", "-m", "of the agent")
	write(t, w.Dir, ".gitignore", "*.o\n")
	write(t, w.Dir, "x.o", "x")
	before := status(t, w)
	tree, err := w.Snapshot(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if after := status(t, w); after != before || must(t, w.Dir, "rev-parse", "HEAD") == base {
		t.Errorf("the worktree changed: %q, %q", before, after)
	}
	files, err := w.Diff(ctx, base, tree, 0)
	if err != nil || len(files) != 3 {
		t.Fatalf("files %+v, %v", files, err)
	}
	commit, err := w.CommitTree(ctx, tree, []string{base}, "fix: it\n\nwhy\n", bot)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Point(ctx, "fix/it", commit, ""); err != nil {
		t.Fatal(err)
	}
	if got := status(t, w); got != "" {
		t.Errorf("not all is in the commit: %s", got)
	}
	if branch, err := w.Branch(ctx); err != nil || branch != "fix/it" {
		t.Errorf("on %q, %v", branch, err)
	}
	if got := must(t, w.Dir, "log", "-1", "--format=%an %ae %cn|%B"); got != "Bot bot@example.invalid Bot|fix: it\n\nwhy" {
		t.Errorf("commit %q", got)
	}
	if err := w.Point(ctx, "fix/it", base, base); err == nil {
		t.Error("a branch that is elsewhere moved")
	}
	if parents, err := w.Parents(ctx, commit); err != nil || !slices.Equal(parents, []string{base}) {
		t.Errorf("parents %v, %v", parents, err)
	}
	if email, err := w.Committer(ctx, commit); err != nil || email != bot.Email {
		t.Errorf("committer %s, %v", email, err)
	}

	// A branch that is new must not be there, and one that is there moves on
	// only.
	if err := clone.Push(ctx, url, commit, "fix/it", "", false); err != nil {
		t.Fatal(err)
	}
	if err := clone.Push(ctx, url, base, "fix/it", "", false); Refused(err) == "" {
		t.Errorf("a new branch that is there: %v", err)
	}
	if err := clone.Push(ctx, url, base, "fix/it", commit, false); Refused(err) == "" {
		t.Errorf("a branch that would go back: %v", err)
	}
	if err := clone.Push(ctx, url, base, "fix/it", base, true); Refused(err) == "" {
		t.Errorf("a branch that is elsewhere: %v", err)
	}
	if err := clone.Push(ctx, url, base, "fix/it", commit, true); err != nil {
		t.Errorf("a branch that is replaced: %v", err)
	}
	if err := clone.Push(ctx, filepath.Join(url, "none"), base, "x", "", false); err == nil || Refused(err) != "" {
		t.Errorf("a remote that is not there: %v", err)
	}
}

func TestMerge(t *testing.T) {
	url, person, clone, w := worktree(t)
	base := must(t, w.Dir, "rev-parse", "HEAD")
	work := func(text string) string {
		t.Helper()
		write(t, w.Dir, "b.txt", text)
		tree, err := w.Snapshot(ctx, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		c, err := w.CommitTree(ctx, tree, []string{must(t, w.Dir, "rev-parse", "HEAD")}, "b", bot)
		if err != nil {
			t.Fatal(err)
		}
		before, _ := w.Commit(ctx, "refs/heads/fix/b")
		if err := w.Point(ctx, "fix/b", c, before); err != nil {
			t.Fatal(err)
		}
		return c
	}
	mine := work("mine\n")
	theirs := func(file, text string) string {
		t.Helper()
		c := commit(t, person, file, text)
		must(t, person, "push", "--quiet", url, "main")
		if err := clone.Fetch(ctx, url); err != nil {
			t.Fatal(err)
		}
		return c
	}
	other := theirs("c.txt", "c\n")
	if yes, err := w.IsAncestor(ctx, other, "HEAD"); err != nil || yes {
		t.Errorf("ancestor %v, %v", yes, err)
	}
	if got, err := w.MergeBase(ctx, "HEAD", other); err != nil || got != base {
		t.Errorf("merge base %s, %v", got, err)
	}
	conflict, err := w.Merge(ctx, other, "Merge main", bot)
	if err != nil || conflict || status(t, w) != "" {
		t.Fatalf("merge: conflict %v, %v, %s", conflict, err, status(t, w))
	}
	merged := must(t, w.Dir, "rev-parse", "HEAD")
	if parents, _ := w.Parents(ctx, merged); !slices.Equal(parents, []string{mine, other}) {
		t.Errorf("parents %v", parents)
	}
	if commits, err := w.Commits(ctx, base, merged); err != nil || len(commits) != 3 {
		t.Errorf("commits %v, %v", commits, err)
	}

	conflicting := theirs("b.txt", "theirs\n")
	if conflict, err = w.Merge(ctx, conflicting, "Merge main", bot); err != nil || !conflict {
		t.Errorf("a conflict: %v, %v", conflict, err)
	}
	if status(t, w) != "" || must(t, w.Dir, "rev-parse", "HEAD") != merged {
		t.Errorf("a conflict left %s", status(t, w))
	}
	if conflict, err = w.MergeStart(ctx, conflicting); err != nil || !conflict {
		t.Fatalf("a conflict: %v, %v", conflict, err)
	}
	if m, err := w.Merging(ctx); err != nil || m != conflicting {
		t.Errorf("merging %s, %v", m, err)
	}
	if files, err := w.Conflicts(ctx); err != nil || !slices.Equal(files, []string{"b.txt"}) {
		t.Errorf("conflicts %v, %v", files, err)
	}
	// An agent resolves it in the files.
	write(t, w.Dir, "b.txt", "mine and theirs\n")
	tree, err := w.Snapshot(ctx, merged)
	if err != nil {
		t.Fatal(err)
	}
	c, err := w.CommitTree(ctx, tree, []string{merged, conflicting}, "Merge main", bot)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Point(ctx, "fix/b", c, merged); err != nil {
		t.Fatal(err)
	}
	if m, _ := w.Merging(ctx); m != "" || status(t, w) != "" {
		t.Errorf("after the merge: merging %q, %s", m, status(t, w))
	}
	if _, err := os.ReadFile(filepath.Join(w.Dir, "b.txt")); err != nil {
		t.Error(err)
	}
}

func TestNested(t *testing.T) {
	_, _, _, w := worktree(t)
	base := must(t, w.Dir, "rev-parse", "HEAD")
	write(t, w.Dir, "a.txt", "two\n")
	nested := filepath.Join(w.Dir, "nested")
	must(t, w.Dir, "init", "--quiet", nested)
	commit(t, nested, "x.txt", "x\n")
	tree, err := w.Snapshot(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.Nested(ctx, base, tree); err != nil || !slices.Equal(got, []string{"nested"}) {
		t.Errorf("nested %v, %v", got, err)
	}
}

func TestRead(t *testing.T) {
	_, person := remote(t)
	write(t, person, ".github/PULL_REQUEST_TEMPLATE.md", "## What\n")
	must(t, person, "add", ".")
	must(t, person, "commit", "--quiet", "-m", "x")
	g := Git{Dir: person}
	if names, err := g.Names(ctx, "main", ".github"); err != nil || !slices.Equal(names, []string{"PULL_REQUEST_TEMPLATE.md"}) {
		t.Errorf("names %v, %v", names, err)
	}
	if names, err := g.Names(ctx, "main", "docs"); err != nil || names != nil {
		t.Errorf("names of a folder that is not there: %v, %v", names, err)
	}
	if text, ok, err := g.Show(ctx, "main", ".github/PULL_REQUEST_TEMPLATE.md"); err != nil || !ok || text != "## What\n" {
		t.Errorf("show %q, %v, %v", text, ok, err)
	}
	if _, ok, err := g.Show(ctx, "main", "none"); err != nil || ok {
		t.Errorf("a file that is not there: %v, %v", ok, err)
	}
	if c, err := g.Commit(ctx, "refs/heads/none"); err != nil || c != "" {
		t.Errorf("a branch that is not there: %q, %v", c, err)
	}
	if b, err := g.Branch(ctx); err != nil || b != "main" {
		t.Errorf("branch %q, %v", b, err)
	}
	must(t, person, "checkout", "--quiet", "--detach")
	if b, err := g.Branch(ctx); err != nil || b != "" {
		t.Errorf("branch %q, %v", b, err)
	}
	if Refused(errors.New("x")) != "" {
		t.Error("an error that is not of git")
	}
}
