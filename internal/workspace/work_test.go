package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/git"
)

var bot = git.User{Name: "Bot", Email: "bot@example.invalid"}

// publishing is the fixture, as it publishes the work of ENG-1.
type publishing struct {
	*fixture
	c      Clone
	person git.Git
	pub    core.Published
}

func newPublishing(t *testing.T) *publishing {
	f := newFixture(t)
	p := &publishing{fixture: f, c: Clone{Dirs: f.dirs, Config: f.cfg, Name: "source", Base: "main"}}
	out := p.out(p.c.CloneDir(f.cfg, "source"), "config", "remote.origin.url")
	p.c.URL = out
	p.person = git.Git{Dir: t.TempDir()}
	p.out("", "clone", "--quiet", out, p.person.Dir)
	return p
}

func (p *publishing) out(dir string, args ...string) string {
	p.t.Helper()
	out, err := git.Git{Dir: dir}.Run(ctx, append([]string{"-c", "user.name=Ann", "-c", "user.email=ann@example.invalid"}, args...)...)
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func (p *publishing) dir() string { return p.dirs.RepoDir("ENG-1", "source") }

// edit changes a file of the worktree, as an agent does.
func (p *publishing) edit(file, text string) {
	p.t.Helper()
	p.write(filepath.Join(p.dir(), file), text)
}

// push commits a file on a branch of the remote, as a person does.
func (p *publishing) push(branch, file, text string) string {
	p.t.Helper()
	p.out(p.person.Dir, "fetch", "--quiet", "origin")
	p.out(p.person.Dir, "checkout", "--quiet", "--detach", "origin/"+branch)
	p.write(filepath.Join(p.person.Dir, file), text)
	p.out(p.person.Dir, "add", "-A")
	p.out(p.person.Dir, "commit", "--quiet", "-m", "by Ann")
	p.out(p.person.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return p.out(p.person.Dir, "rev-parse", "HEAD")
}

func (p *publishing) work() Work {
	p.t.Helper()
	k, err := p.c.Work(ctx, "ENG-1", p.pub)
	if err != nil {
		p.t.Fatal(err)
	}
	return k
}

// publication is what is published of the work that is there.
func (p *publishing) publication(message string) core.Publication {
	k := p.work()
	out := core.Publication{Branch: "fix/x", Base: "main", Last: p.pub.Head, Parent: k.Parent, With: k.With, Message: message}
	if k.Changed {
		out.Tree = k.Tree
	}
	return out
}

func (p *publishing) publish(message string) Pushed {
	p.t.Helper()
	out, err := p.c.Publish(ctx, "ENG-1", p.publication(message), bot, nil)
	if err != nil {
		p.t.Fatal(err)
	}
	if out.Refused == "" {
		p.pub = core.Published{Branch: "fix/x", Head: out.Head}
	}
	return out
}

// remote is a branch of the remote: its commits that main lacks, the oldest
// first, as author and subject.
func (p *publishing) remote(branch string) string {
	p.t.Helper()
	return p.out(p.c.URL, "log", "--reverse", "--format=%an: %s", "main.."+branch)
}

func (p *publishing) guarded(want string) {
	p.t.Helper()
	dev := p.role("dev", 1)
	if err := dev.Prepare(documents()); err != nil {
		p.t.Fatal(err)
	}
	err := dev.Check(ctx)
	if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
		p.t.Errorf("guard: %v, want %q", err, want)
	}
}

func TestPublish(t *testing.T) {
	p := newPublishing(t)
	if k := p.work(); k.Changed || len(k.Files) != 0 || k.Head != k.Parent {
		t.Errorf("work %+v", k)
	}
	// What an agent commits against its rules is work like the rest.
	p.edit("main.go", "package one\n")
	p.git(p.dir(), "commit", "--quiet", "--all", "-m", "of the agent")
	p.edit("new.go", "package new\n")
	k := p.work()
	if !k.Changed || len(k.Files) != 2 || k.Parent == k.Head {
		t.Errorf("work %+v", k)
	}
	if taken, err := p.c.Taken(ctx, "ENG-1", "fix/x"); err != nil || taken {
		t.Errorf("taken %v, %v", taken, err)
	}
	out := p.publish("fix: it")
	if got := p.remote("fix/x"); got != "Bot: fix: it" || out.Head != p.out(p.c.URL, "rev-parse", "fix/x") {
		t.Errorf("published %q", got)
	}
	p.guarded("")
	if st, err := (git.Git{Dir: p.dir()}).State(ctx); err != nil || st.Status != "" {
		t.Errorf("left %q, %v", st.Status, err)
	}
	for branch, want := range map[string]bool{"fix/x": false, "main": true, "fix/y": false} {
		if taken, err := p.c.Taken(ctx, "ENG-1", branch); err != nil || taken != want {
			t.Errorf("%s is taken: %v, %v", branch, taken, err)
		}
	}
	// Nothing changed, so the same call does nothing.
	if again := p.publish("fix: it"); again != out {
		t.Errorf("published %+v, then %+v", out, again)
	}
	// Another round is another commit, also when the agent commits on the
	// branch.
	p.edit("main.go", "package two\n")
	p.git(p.dir(), "commit", "--quiet", "--all", "-m", "of the agent")
	p.guarded("")
	p.publish("fix: that too")
	if got := p.remote("fix/x"); got != "Bot: fix: it\nBot: fix: that too" {
		t.Errorf("published %q", got)
	}
	p.guarded("")
	// What is published stays below the work.
	p.git(p.dir(), "reset", "--quiet", "--hard", "HEAD~1")
	if _, err := p.c.Work(ctx, "ENG-1", p.pub); err == nil || !strings.Contains(err.Error(), "which is published on fix/x") {
		t.Errorf("got %v", err)
	}
	p.guarded("the refs of source: refs/heads/fix/x")
}

// A person who rewrites the branch on GitHub has the last word on it.
func TestRewritten(t *testing.T) {
	p := newPublishing(t)
	p.edit("main.go", "package one\n")
	p.publish("fix: it")
	p.out(p.person.Dir, "fetch", "--quiet", "origin")
	p.out(p.person.Dir, "checkout", "--quiet", "--detach", "origin/main")
	p.write(filepath.Join(p.person.Dir, "main.go"), "package ann\n")
	p.out(p.person.Dir, "commit", "--quiet", "--all", "-m", "by Ann")
	p.out(p.person.Dir, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/fix/x")
	if fresh, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil || fresh {
		t.Errorf("sync %v, %v", fresh, err)
	}
	if _, err := p.c.Work(ctx, "ENG-1", p.pub); err == nil || !strings.Contains(err.Error(), "fix/x of source was rewritten") {
		t.Errorf("got %v", err)
	}
}

func TestUnpublishedAndGiveUp(t *testing.T) {
	p := newPublishing(t)
	is := func(want bool) {
		t.Helper()
		if got, err := p.c.Unpublished(ctx, "ENG-1", p.pub); err != nil || got != want {
			t.Errorf("unpublished %v, %v", got, err)
		}
	}
	p.pub.Branch = "fix/x"
	is(false)
	p.edit("main.go", "package one\n")
	p.publish("fix: it")
	is(false)
	p.push("main", "main.go", "package ann\n")
	if err := p.c.GiveUp(ctx, "ENG-1"); err != nil {
		t.Fatal(err)
	}
	if out, err := p.c.TakeBase(ctx, "ENG-1", "fix/x", "x", false, bot); err != nil || out.Head != "" {
		t.Fatalf("%+v, %v", out, err)
	}
	is(false)
	if err := p.c.GiveUp(ctx, "ENG-1"); err != nil {
		t.Fatal(err)
	}
	if st, err := (git.Git{Dir: p.dir()}).State(ctx); err != nil || st.Status != "" || st.Head != p.pub.Head {
		t.Errorf("left %+v, %v", st, err)
	}
	p.git(p.dir(), "commit", "--quiet", "--allow-empty", "-m", "more")
	is(true)
}

// A call that was cut off goes on where it was.
func TestPublishAgain(t *testing.T) {
	p := newPublishing(t)
	p.edit("main.go", "package one\n")
	pub := p.publication("fix: it")
	w := git.Git{Dir: p.dir()}
	commit, err := p.c.commit(ctx, w, pub, "refs/heads/fix/x", "", bot)
	if err != nil {
		t.Fatal(err)
	}
	// Here it was killed. The next one reads the work anew.
	again := p.publication("fix: it")
	if again != pub {
		t.Errorf("read %+v, then %+v", pub, again)
	}
	if out := p.publish("fix: it"); out.Head != commit {
		t.Errorf("made another commit: %+v, %s", out, commit)
	}
	p.pub = core.Published{Branch: "fix/x"}
	if again := p.publication("fix: it"); again.Tree != "" || again.Parent != commit {
		t.Errorf("after the push: %+v", again)
	}
	// A killed one left a ref between two of its notes.
	p.edit("main.go", "package two\n")
	if err := p.dirs.keepRef("source", "refs/heads/fix/x", commit, strings.Repeat("1", 40)); err != nil {
		t.Fatal(err)
	}
	p.guarded("")
}

func TestPublishWithOthers(t *testing.T) {
	p := newPublishing(t)
	p.edit("main.go", "package one\n")
	p.publish("fix: it")
	// They pushed while the agent worked elsewhere.
	p.push("fix/x", "ann.txt", "ann\n")
	p.edit("bot.txt", "bot\n")
	out := p.publish("fix: more")
	if out.Others != 1 {
		t.Errorf("published %+v", out)
	}
	if got := p.remote("fix/x"); got != "Bot: fix: it\nAnn: by Ann\nBot: fix: more\nBot: Merge branch 'fix/x'" && got != "Bot: fix: it\nBot: fix: more\nAnn: by Ann\nBot: Merge branch 'fix/x'" {
		t.Errorf("published %q", got)
	}
	p.guarded("")
	// They pushed and the agent changed nothing.
	head := p.push("fix/x", "ann.txt", "ann again\n")
	if out = p.publish(""); out.Head != head || out.Others != 1 {
		t.Errorf("published %+v, want %s", out, head)
	}
	// A stage that begins takes theirs in as well.
	head = p.push("fix/x", "ann.txt", "ann once more\n")
	if fresh, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil || !fresh || p.out(p.dir(), "rev-parse", "HEAD") != head {
		t.Errorf("sync %v, %v", fresh, err)
	}
	p.guarded("")
	k := p.work()
	if k.Changed || k.Parent != head {
		t.Errorf("work %+v", k)
	}
	// Theirs may hold what may not be published.
	head = p.push("fix/x", "ann.txt", "ENG-1\n")
	var checked []string
	refused, err := p.c.Publish(ctx, "ENG-1", p.publication(""), bot, func(_ git.Git, commits []string) (string, error) {
		checked = commits
		return "the commit holds ENG-1", nil
	})
	// What the stage took in as it began is among them.
	if err != nil || refused.Refused != "the commit holds ENG-1" || len(checked) != 2 || checked[1] != head {
		t.Errorf("got %+v, %v, checked %v", refused, err, checked)
	}
	// And conflict.
	p.edit("ann.txt", "bot\n")
	if out = p.publish("fix: ann"); !strings.Contains(out.Refused, "conflicts with commits that others pushed to fix/x of source") {
		t.Errorf("got %+v", out)
	}
	if st, err := (git.Git{Dir: p.dir()}).State(ctx); err != nil || st.Status != "" {
		t.Errorf("left %q, %v", st.Status, err)
	}
}

func TestPublishRefused(t *testing.T) {
	p := newPublishing(t)
	hook := filepath.Join(p.c.URL, "hooks", "pre-receive")
	p.write(hook, "#!/bin/sh\necho 'a rule of the repository' >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	p.edit("main.go", "package one\n")
	if out := p.publish("fix: it"); !strings.Contains(out.Refused, "GitHub refused the push to fix/x of source") || !strings.Contains(out.Refused, "a rule of the repository") {
		t.Errorf("got %+v", out)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	// Someone took the name meanwhile, which another try finds out.
	if taken, err := p.c.Taken(ctx, "ENG-1", "fix/x"); err != nil || taken {
		t.Errorf("taken %v, %v", taken, err)
	}
	p.push("main", "ann.txt", "ann\n")
	p.out(p.person.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/fix/x")
	local, _ := git.Git{Dir: p.dir()}.Commit(ctx, "refs/heads/fix/x")
	if err := p.c.git().Push(ctx, p.c.URL, local, "fix/x", "", false); err == nil || !strings.Contains(git.Refused(err), "stale info") {
		t.Errorf("got %v", err)
	}
	if _, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil {
		t.Fatal(err)
	}
	if taken, err := p.c.Taken(ctx, "ENG-1", "fix/x"); err != nil || !taken {
		t.Errorf("taken %v, %v", taken, err)
	}
	if k := p.work(); !k.Ahead {
		t.Errorf("work %+v", k)
	}
}

func TestSync(t *testing.T) {
	p := newPublishing(t)
	head := p.push("main", "ann.txt", "ann\n")
	if fresh, err := p.c.Sync(ctx, "ENG-1", ""); err != nil || !fresh || p.out(p.dir(), "rev-parse", "HEAD") != head {
		t.Errorf("sync %v, %v", fresh, err)
	}
	p.edit("main.go", "package one\n")
	if fresh, err := p.c.Sync(ctx, "ENG-1", ""); err != nil || fresh {
		t.Errorf("sync of work %v, %v", fresh, err)
	}
	p.publish("fix: it")
	if fresh, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil || !fresh {
		t.Errorf("sync of a branch %v, %v", fresh, err)
	}
	// Work on the branch stays, and the branch of another stays too.
	p.edit("main.go", "package two\n")
	p.push("fix/x", "ann.txt", "ann again\n")
	if fresh, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil || fresh {
		t.Errorf("sync of work on a branch %v, %v", fresh, err)
	}
	// A folder that is gone is made again, on the branch.
	for _, local := range []bool{true, false} {
		if err := os.RemoveAll(p.dirs.IssueDir("ENG-1")); err != nil {
			t.Fatal(err)
		}
		if !local {
			p.out(p.c.CloneDir(p.cfg, "source"), "worktree", "prune")
			p.out(p.c.CloneDir(p.cfg, "source"), "branch", "--quiet", "-D", "fix/x")
		}
		if fresh, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil || !fresh {
			t.Fatalf("sync %v, %v", fresh, err)
		}
		if branch, err := (git.Git{Dir: p.dir()}).Branch(ctx); err != nil || branch != "fix/x" {
			t.Errorf("on %q, %v", branch, err)
		}
		p.guarded("")
	}
	if err := os.RemoveAll(p.dirs.IssueDir("ENG-1")); err != nil {
		t.Fatal(err)
	}
	if fresh, err := p.c.Sync(ctx, "ENG-1", "fix/none"); err != nil || !fresh {
		t.Errorf("sync %v, %v", fresh, err)
	}
}

func TestTakeBase(t *testing.T) {
	for _, flat := range []bool{false, true} {
		p := newPublishing(t)
		p.edit("main.go", "package one\n")
		p.publish("fix: it")
		take := func() Pushed {
			t.Helper()
			out, err := p.c.TakeBase(ctx, "ENG-1", "fix/x", "the base", flat, bot)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		if out := take(); out.Head != p.pub.Head {
			t.Errorf("a base that is there: %+v", out)
		}
		base := p.push("main", "ann.txt", "ann\n")
		out := take()
		if got := p.out(p.c.URL, "rev-parse", "fix/x"); out.Head != got || out.Refused != "" {
			t.Errorf("took %+v, pushed %s", out, got)
		}
		want := "Bot: fix: it\nBot: the base"
		if flat {
			want = "Bot: the base"
		}
		if got := p.remote("fix/x"); got != want {
			t.Errorf("flat %v: %q", flat, got)
		}
		if got := p.out(p.c.URL, "merge-base", "fix/x", "main"); got != base {
			t.Errorf("flat %v: on %s, want %s", flat, got, base)
		}
		p.pub.Head = out.Head
		p.guarded("")

		// A conflict stays in the files, for an agent.
		base = p.push("main", "main.go", "package ann\n")
		for range 2 {
			if out = take(); out.Head != "" || out.Refused != "" {
				t.Errorf("a conflict: %+v", out)
			}
		}
		if b := p.read(filepath.Join(p.dir(), "main.go")); !strings.Contains(b, "<<<<<<<") {
			t.Errorf("main.go %q", b)
		}
		p.edit("main.go", "package both\n")
		k := p.work()
		if k.With != base || !k.Changed || len(k.Files) != 1 || k.Files[0].Path != "main.go" {
			t.Errorf("work %+v", k)
		}
		pub := p.publication("resolve")
		pub.Flat = flat
		if out, err := p.c.Publish(ctx, "ENG-1", pub, bot, nil); err != nil || out.Refused != "" {
			t.Fatalf("published %+v, %v", out, err)
		}
		if got := p.out(p.c.URL, "show", "fix/x:main.go") + " " + p.out(p.c.URL, "merge-base", "fix/x", "main"); got != "package both "+base {
			t.Errorf("flat %v: %q", flat, got)
		}
		p.pub.Head = p.out(p.c.URL, "rev-parse", "fix/x")
		p.guarded("")
		// A rebase leaves what others committed.
		p.push("fix/x", "ann.txt", "ann again\n")
		if _, err := p.c.Sync(ctx, "ENG-1", "fix/x"); err != nil {
			t.Fatal(err)
		}
		p.push("main", "more.txt", "more\n")
		out = take()
		if flat != strings.Contains(out.Refused, "of ann@example.invalid, which a rebase would rewrite") {
			t.Errorf("flat %v: %+v", flat, out)
		}
	}
}

func TestRemove(t *testing.T) {
	p := newPublishing(t)
	p.edit("main.go", "package one\n")
	p.publish("fix: it")
	p.edit("main.go", "package two\n")
	for range 2 {
		if err := p.c.Remove(ctx, "ENG-1", "fix/x"); err != nil {
			t.Fatal(err)
		}
	}
	clone := git.Git{Dir: p.c.CloneDir(p.cfg, "source")}
	if refs, err := clone.Refs(ctx); err != nil || len(refs) != 0 {
		t.Errorf("refs %v, %v", refs, err)
	}
	if list := p.out(clone.Dir, "worktree", "list"); strings.Contains(list, "ENG-1") {
		t.Errorf("worktrees %s", list)
	}
	if _, err := os.Stat(p.dir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the worktree is there: %v", err)
	}
	if got := p.remote("fix/x"); got != "Bot: fix: it" {
		t.Errorf("the branch of the remote: %q", got)
	}
}
