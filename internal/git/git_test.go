package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

// must runs git in dir as a person does.
func must(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Git{Dir: dir}.Run(ctx, append([]string{"-c", "user.name=A Person", "-c", "user.email=person@example.invalid"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// remote is a repository with a branch main, and the clone of a person who
// pushes to it.
func remote(t *testing.T) (url, person string) {
	t.Helper()
	dir := t.TempDir()
	url, person = filepath.Join(dir, "remote.git"), filepath.Join(dir, "person")
	must(t, dir, "init", "--quiet", "--bare", "--initial-branch=main", url)
	must(t, dir, "init", "--quiet", "--initial-branch=main", person)
	commit(t, person, "a.txt", "one\n")
	must(t, person, "push", "--quiet", url, "main")
	return url, person
}

func commit(t *testing.T, dir, file, text string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	must(t, dir, "add", file)
	must(t, dir, "commit", "--quiet", "-m", "change "+file)
	return must(t, dir, "rev-parse", "HEAD")
}

func TestClone(t *testing.T) {
	url, person := remote(t)
	clone := filepath.Join(t.TempDir(), "repos", "app")
	for range 2 {
		if err := Clone(ctx, clone, url, "a-token"); err != nil {
			t.Fatal(err)
		}
	}
	g := Git{Dir: clone}
	if refs, err := g.Refs(ctx); err != nil || len(refs) != 0 {
		t.Errorf("a clone has branches of its own: %v, %v", refs, err)
	}
	if got := must(t, clone, "rev-parse", "refs/remotes/origin/main"); got != must(t, person, "rev-parse", "main") {
		t.Errorf("origin/main is %s", got)
	}
	// Neither the clone nor its configuration holds the token.
	err := filepath.WalkDir(clone, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if strings.Contains(string(b), "a-token") || strings.Contains(string(b), "YS10b2tlbg") {
			t.Errorf("%s holds the token", path)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	// A branch that is gone goes.
	must(t, person, "push", "--quiet", url, "main:refs/heads/topic")
	if err := g.Fetch(ctx, url); err != nil {
		t.Fatal(err)
	}
	must(t, clone, "rev-parse", "refs/remotes/origin/topic")
	must(t, person, "push", "--quiet", url, ":refs/heads/topic")
	if err := g.Fetch(ctx, url); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/topic"); err == nil {
		t.Error("origin/topic stayed")
	}
	if err := Clone(ctx, filepath.Join(t.TempDir(), "x"), filepath.Join(url, "none"), ""); err == nil || !strings.Contains(err.Error(), "git fetch: ") {
		t.Errorf("got %v", err)
	}
}

// TestWorktree makes the worktree of an issue, brings it to the newest
// base while it holds no work, and leaves work alone.
func TestWorktree(t *testing.T) {
	url, person := remote(t)
	dir := t.TempDir()
	clone, path := filepath.Join(dir, "repos", "app"), filepath.Join(dir, "worktrees", "ENG-1", "repos", "app")
	if err := Clone(ctx, clone, url, ""); err != nil {
		t.Fatal(err)
	}
	g, w := Git{Dir: clone}, Git{Dir: path}
	worktree := func(want bool, head string) {
		t.Helper()
		fresh, err := g.Worktree(ctx, path, "main")
		if err != nil || fresh != want {
			t.Errorf("fresh %v, %v", fresh, err)
		}
		if st, err := w.State(ctx); err != nil || st.Head != head {
			t.Errorf("at %s, %v; want %s", st.Head, err, head)
		}
	}
	first := must(t, person, "rev-parse", "main")
	worktree(true, first)
	second := commit(t, person, "b.txt", "two\n")
	must(t, person, "push", "--quiet", url, "main")
	worktree(true, first) // not fetched yet
	if err := g.Fetch(ctx, url); err != nil {
		t.Fatal(err)
	}
	worktree(true, second)
	// A change that is not committed stays, and the worktree with it.
	if err := os.WriteFile(filepath.Join(path, "new.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := commit(t, person, "c.txt", "three\n")
	must(t, person, "push", "--quiet", url, "main")
	if err := g.Fetch(ctx, url); err != nil {
		t.Fatal(err)
	}
	worktree(false, second)
	if st, _ := w.State(ctx); st.Status != "?? new.txt\n" {
		t.Errorf("status %q", st.Status)
	}
	changed := func(want bool) {
		t.Helper()
		if got, err := w.Changed(ctx, "main"); err != nil || got != want {
			t.Errorf("changed %v, %v", got, err)
		}
	}
	changed(true)
	// So does a commit.
	local := commit(t, path, "new.txt", "new\n")
	worktree(false, local)
	changed(true)
	for c, want := range map[string]bool{local: false, second: true, first: true} {
		if got, err := w.OnBranch(ctx, c); err != nil || got != want {
			t.Errorf("%s is on a branch: %v, %v", c, got, err)
		}
	}
	must(t, path, "checkout", "--quiet", "--detach", second)
	changed(false) // behind the base
	worktree(true, third)
	changed(false)
	if _, err := w.Changed(ctx, "none"); err == nil {
		t.Error("a base that is not there")
	}
	// And the branch of the issue.
	must(t, path, "switch", "--quiet", "-c", "fix/a-thing")
	worktree(false, third)
	refs, err := g.Refs(ctx)
	if err != nil || len(refs) != 1 || refs["refs/heads/fix/a-thing"] != third {
		t.Errorf("refs %v, %v", refs, err)
	}
	if _, err := g.Worktree(ctx, path, "none"); err == nil || err.Error() != "no branch none" {
		t.Errorf("got %v", err)
	}
	// A folder that was removed by hand is made again.
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	worktree(true, third)
	if err := g.RemoveWorktree(ctx, path); err != nil {
		t.Fatal(err)
	}
	if out := must(t, clone, "worktree", "list"); strings.Contains(out, "ENG-1") {
		t.Errorf("worktrees %s", out)
	}
}

// TestHermetic keeps the configuration of the person, and what points git
// elsewhere, out.
func TestHermetic(t *testing.T) {
	url, _ := remote(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[url \"/nowhere/\"]\n\tinsteadOf = "+url+"\n[core]\n\thooksPath = "+home+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "post-checkout"), []byte("#!/bin/sh\ntouch "+home+"/ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_DIR", "/nowhere")
	t.Setenv("SSL_CERT_FILE", "/some/ca.pem")
	dir := t.TempDir()
	if err := Clone(ctx, filepath.Join(dir, "app"), url, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := (Git{Dir: filepath.Join(dir, "app")}).Worktree(ctx, filepath.Join(dir, "w"), "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "ran")); err == nil {
		t.Error("a hook of the person ran")
	}
	env := strings.Join(Git{Token: "tok"}.env(), "\n")
	for _, want := range []string{"GIT_SSL_CAINFO=/some/ca.pem", "GIT_TERMINAL_PROMPT=0", "http.https://github.com/.extraHeader", "Authorization: Basic eC1hY2Nlc3MtdG9rZW46dG9r"} {
		if !strings.Contains(env, want) {
			t.Errorf("the environment lacks %s", want)
		}
	}
	if strings.Contains(env, "GIT_DIR") || strings.Contains(strings.Join(Git{}.env(), "\n"), "extraHeader") {
		t.Error("the environment has too much")
	}
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locks", "app.lock")
	unlock, err := Lock(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := Lock(short, path); err == nil {
		t.Fatal("two locks at once")
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		unlock()
	}()
	again, err := Lock(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	again()
}
