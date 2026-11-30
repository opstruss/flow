package workspace

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/git"
)

// fixture is a workspace with one repository, its clone, and the worktree
// of ENG-1.
type fixture struct {
	t    *testing.T
	dirs Dirs
	cfg  *config.Config
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	b, err := os.ReadFile("../config/testdata/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg.Repos, "catalog")
	f := &fixture{t: t, cfg: cfg, dirs: Dirs{Root: t.TempDir(), Work: t.TempDir()}}
	remote := filepath.Join(t.TempDir(), "remote.git")
	person := filepath.Join(t.TempDir(), "person")
	f.git("", "init", "--quiet", "--bare", "--initial-branch=main", remote)
	f.git("", "init", "--quiet", "--initial-branch=main", person)
	f.write(filepath.Join(person, "main.go"), "package main\n")
	f.git(person, "add", ".")
	f.git(person, "commit", "--quiet", "-m", "start")
	f.git(person, "push", "--quiet", remote, "main")
	clone := f.dirs.CloneDir(cfg, "source")
	if err := git.Clone(ctx, clone, remote, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := (git.Git{Dir: clone}).Worktree(ctx, f.dirs.RepoDir("ENG-1", "source"), "main"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) git(dir string, args ...string) {
	f.t.Helper()
	if _, err := (git.Git{Dir: dir}).Run(ctx, append([]string{"-c", "user.name=A", "-c", "user.email=a@example.invalid"}, args...)...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) write(path, text string) {
	f.t.Helper()
	put(f.t, path, text)
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) role(stage string, attempt int) Role {
	f.t.Helper()
	for _, s := range f.cfg.Stages {
		if s.Name == stage {
			return Role{Dirs: f.dirs, Config: f.cfg, Issue: "ENG-1", Stage: s, Attempt: attempt}
		}
	}
	f.t.Fatalf("no stage %s", stage)
	return Role{}
}

// files are the files under a folder, by their paths.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var stopped = time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

func documents() Documents {
	return Documents{
		Issue: core.Full{Issue: core.Issue{Key: "ENG-1", Type: "bug", Priority: 2, BlockedBy: []string{"ENG-7"}}, Title: "Empty config\npanics", Body: "Run it with no file.\n",
			Comments: []core.Comment{
				{ID: "c1", Author: "Ann", Body: "It is urgent.\n", At: stopped.Add(-time.Hour)},
				{ID: core.CommentID("ENG-1", "status"), Author: "Owner", Body: "**OpsTruss Flow**: running", At: stopped},
				{ID: "c2", Body: "Use the default.", At: stopped.Add(time.Hour)},
			}},
		Board: []core.BoardIssue{{Key: "ENG-1", Title: "self"}, {Key: "ENG-2", Title: "A | B", State: "in_progress", Flow: "run", BlockedBy: []string{"ENG-3"}}, {Key: "ENG-3", Title: "C", Flow: "off"}},
		Since: stopped,
	}
}

// TestPlan makes the folder of the planner, takes what it wrote, and gives
// it back to a new attempt with what a person changed of it.
func TestPlan(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.dirs.Root, ".specify", "templates", "spec-template.md"), "# Spec\n")
	f.write(filepath.Join(f.dirs.Root, ".specify", "feature.json"), `{"feature_directory":"specs/other"}`)
	f.write(filepath.Join(f.dirs.Root, ".claude", "skills", "speckit-plan", "SKILL.md"), "plan\n")
	f.write(filepath.Join(f.dirs.Root, ".claude", "settings.json"), `{"permissions":{"allow":["Bash(*)"]}}`)
	f.write(filepath.Join(f.dirs.Root, "context", "source.md"), "# Source\n")
	f.write(filepath.Join(f.dirs.Root, "context", "other.md"), "# Other\n")
	f.write(filepath.Join(f.dirs.Root, "specs", "ENG-2", "spec.md"), "of another issue\n")
	r := f.role("plan", 1)
	if err := r.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	if got, want := files(t, r.Dir()), []string{".claude/settings.json", ".claude/skills/speckit-plan/SKILL.md", ".specify/feature.json",
		".specify/templates/spec-template.md", "context/source.md", "specs/ENG-1/answers.md", "specs/ENG-1/board.md", "specs/ENG-1/comments.md", "specs/ENG-1/issue.md"}; !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	docs := filepath.Join(r.Dir(), "specs", "ENG-1")
	if got := f.read(filepath.Join(docs, "issue.md")); got != "# ENG-1: Empty config panics\n\n- Type: bug\n- Priority: high\n- Blocked by: ENG-7\n\nRun it with no file.\n" {
		t.Errorf("issue.md %q", got)
	}
	if got := f.read(filepath.Join(docs, "comments.md")); got != "# Comments on ENG-1\n\n## Ann, 2026-11-30 08:00 UTC\n\nIt is urgent.\n\n## someone, 2026-11-30 10:00 UTC, new since the issue stopped\n\nUse the default.\n" {
		t.Errorf("comments.md %q", got)
	}
	if got := f.read(filepath.Join(docs, "answers.md")); got != "# What people said on ENG-1 since it stopped\n\n## someone, 2026-11-30 10:00 UTC\n\nUse the default.\n" || r.Answers() != "answers.md" {
		t.Errorf("answers.md %q", got)
	}
	if got := f.read(filepath.Join(docs, "board.md")); strings.Contains(got, "self") || !strings.Contains(got, "| ENG-2 | in_progress | run | ENG-3 | A \\| B |\n| ENG-3 | - | off | - | C |\n") {
		t.Errorf("board.md %q", got)
	}
	if got := f.read(filepath.Join(r.Dir(), ".specify", "feature.json")); got != `{"feature_directory":"specs/ENG-1"}`+"\n" {
		t.Errorf("feature.json %q", got)
	}
	if typ, err := r.Type(); err != nil || typ != "bug" {
		t.Errorf("type %q, %v", typ, err)
	}
	if _, err := os.Stat(f.dirs.SpecsDir("ENG-1")); err == nil {
		t.Error("the stage made the official folder before it ended")
	}
	// The agent writes its documents and its result.
	if _, err := r.Result(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a result before the agent: %v", err)
	}
	for name, text := range map[string]string{"spec.md": "# Spec 1\n", "plan.md": "# Plan 1\n", "tasks.md": "- [ ] T001\n", "contracts/api.yaml": "a: 1\n", core.ResultFile: `{"verdict":"pass"}`} {
		f.write(filepath.Join(docs, name), text)
	}
	if err := os.Symlink(filepath.Join(f.dirs.Root, "specs", "ENG-2", "spec.md"), filepath.Join(docs, "stolen.md")); err != nil {
		t.Fatal(err)
	}
	if err := r.Check(ctx); err != nil {
		t.Error(err)
	}
	if b, err := r.Result(); err != nil || string(b) != `{"verdict":"pass"}` {
		t.Errorf("result %s, %v", b, err)
	}
	got, err := r.Collect()
	if want := []string{"contracts/api.yaml", "plan.md", "spec.md", "tasks.md"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("collected %v, %v", got, err)
	}
	if got := files(t, f.dirs.SpecsDir("ENG-1")); !slices.Equal(got, []string{"contracts/api.yaml", "plan.md", "spec.md", "tasks.md"}) {
		t.Errorf("specs %v", got)
	}
	if in, err := r.WorkflowInput(nil); err != nil || in.Planned || in.Base != "bug" || !in.Documents["issue"] || in.Documents["plan"] {
		t.Errorf("got %+v, %v", in, err)
	}
	// An attempt that goes on keeps its result, and what its skills keep,
	// and is still one of a bug without a plan.
	f.write(filepath.Join(r.Dir(), ".specify", "bugs", "x.md"), "mine\n")
	feature := documents()
	feature.Issue.Type = "feature"
	if err := r.Prepare(feature); err != nil {
		t.Fatal(err)
	}
	if typ, err := r.Type(); err != nil || typ != "feature" {
		t.Errorf("type %q, %v", typ, err)
	}
	if _, err := r.Result(); err != nil {
		t.Errorf("the result of an attempt that goes on: %v", err)
	}
	if in, err := r.WorkflowInput(nil); err != nil || in.Planned || in.Base != "bug" || f.read(filepath.Join(r.Dir(), ".specify", "bugs", "x.md")) != "mine\n" {
		t.Errorf("got %+v, %v", in, err)
	}
	// A new one starts without it, from the official documents.
	f.write(filepath.Join(f.dirs.SpecsDir("ENG-1"), "spec.md"), "# Spec of a person\n")
	f.write(filepath.Join(f.dirs.SpecsDir("ENG-1"), "notes", "plan_reviewer", "review.md"), "no\n")
	again := f.role("plan", 2)
	d := documents()
	d.Since = time.Time{}
	if err := again.Prepare(d); err != nil {
		t.Fatal(err)
	}
	if in, err := again.WorkflowInput(nil); err != nil || !in.Planned {
		t.Errorf("got %+v, %v", in, err)
	}
	for _, name := range []string{".specify/bugs", "specs/ENG-1/answers.md", "specs/ENG-1/stolen.md"} {
		if _, err := os.Stat(filepath.Join(r.Dir(), name)); err == nil {
			t.Errorf("%s of the attempt before", name)
		}
	}
	if _, err := again.Result(); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the result of the attempt before: %v", err)
	}
	if got := f.read(filepath.Join(docs, "spec.md")); got != "# Spec of a person\n" {
		t.Errorf("spec.md %q", got)
	}
	if _, err := os.Stat(filepath.Join(docs, "notes")); err == nil {
		t.Error("the planner got the notes of another role")
	}
}

// TestRoles gives each role its own documents, and takes what it wrote.
func TestRoles(t *testing.T) {
	f := newFixture(t)
	for name, text := range map[string]string{"spec.md": "# Spec\n", "plan.md": "# Plan\n", "tasks.md": "- [ ] T001\n", "research.md": "# Research\n",
		"contracts/api.yaml": "a: 1\n", "checklists/requirements.md": "- [ ] x\n", "notes/planner/x.md": "x\n", "briefs/plan-1-plan.md": "x\n"} {
		f.write(filepath.Join(f.dirs.SpecsDir("ENG-1"), name), text)
	}
	docs := documents()
	docs.Since = time.Time{}
	review := f.role("plan_review", 1)
	// What the role got before and does not get now goes. The plan comes
	// with what belongs to it.
	f.write(filepath.Join(review.Dir(), "specs", "ENG-1", "tasks.md"), "old\n")
	if err := review.Prepare(docs); err != nil {
		t.Fatal(err)
	}
	if got, want := files(t, filepath.Join(review.Dir(), "specs")), []string{"ENG-1/contracts/api.yaml", "ENG-1/issue.md", "ENG-1/plan.md", "ENG-1/research.md", "ENG-1/spec.md"}; !slices.Equal(got, want) {
		t.Errorf("the reviewer of the plan gets %v", got)
	}
	// Also a part of the plan that is gone.
	if err := os.Remove(filepath.Join(f.dirs.SpecsDir("ENG-1"), "research.md")); err != nil {
		t.Fatal(err)
	}
	if err := review.Prepare(docs); err != nil {
		t.Fatal(err)
	}
	if got, want := files(t, filepath.Join(review.Dir(), "specs")), []string{"ENG-1/contracts/api.yaml", "ENG-1/issue.md", "ENG-1/plan.md", "ENG-1/spec.md"}; !slices.Equal(got, want) {
		t.Errorf("the reviewer of the plan gets %v", got)
	}
	f.write(filepath.Join(review.Dir(), "specs", "ENG-1", "review.md"), "fine\n")
	f.write(filepath.Join(review.Dir(), "specs", "ENG-1", "spec.md"), "# Changed by the reviewer\n")
	if got, err := review.Collect(); err != nil || !slices.Equal(got, []string{"review.md"}) {
		t.Errorf("collected %v, %v", got, err)
	}
	if f.read(filepath.Join(f.dirs.SpecsDir("ENG-1"), "spec.md")) != "# Spec\n" || f.read(filepath.Join(f.dirs.SpecsDir("ENG-1"), "notes", "plan_reviewer", "review.md")) != "fine\n" {
		t.Error("the reviewer changed the spec, or its notes are gone")
	}

	dev := f.role("dev", 1)
	if err := dev.Prepare(docs); err != nil {
		t.Fatal(err)
	}
	if got, want := files(t, filepath.Join(dev.Dir(), "specs")), []string{"ENG-1/contracts/api.yaml", "ENG-1/issue.md", "ENG-1/plan.md", "ENG-1/spec.md", "ENG-1/tasks.md"}; !slices.Equal(got, want) {
		t.Errorf("the developer gets %v", got)
	}
	if n, err := dev.TasksLeft(); err != nil || n != 1 {
		t.Errorf("%d tasks, %v", n, err)
	}
	tasks := filepath.Join(dev.Dir(), "specs", "ENG-1", "tasks.md")
	f.write(tasks, "- [x] T001\n")
	// An attempt that goes on keeps the marks of its tasks.
	if err := dev.Prepare(docs); err != nil || f.read(tasks) != "- [x] T001\n" {
		t.Errorf("tasks.md %q, %v", f.read(tasks), err)
	}
	if n, err := dev.TasksLeft(); err != nil || n != 0 {
		t.Errorf("%d tasks, %v", n, err)
	}
	if n, err := f.role("review", 1).TasksLeft(); err != nil || n != 0 {
		t.Errorf("%d tasks, %v", n, err)
	}
	if _, err := dev.Collect(); err != nil || f.read(filepath.Join(f.dirs.SpecsDir("ENG-1"), "tasks.md")) != "- [x] T001\n" {
		t.Errorf("tasks.md %q, %v", f.read(filepath.Join(f.dirs.SpecsDir("ENG-1"), "tasks.md")), err)
	}
}

// TestLinks keeps the flow from writing where a link of the agent leads.
func TestLinks(t *testing.T) {
	f := newFixture(t)
	r := f.role("plan", 1)
	if err := r.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	f.write(filepath.Join(outside, "mine"), "mine\n")
	for _, link := range []string{".claude", ".specify", "specs/ENG-1/issue.md"} {
		path := filepath.Join(r.Dir(), link)
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "mine"), path); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Check(ctx); err == nil || !strings.Contains(err.Error(), ".claude") {
		t.Errorf("got %v", err)
	}
	// They are put back as they should be.
	if err := r.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	if f.read(filepath.Join(outside, "mine")) != "mine\n" || !strings.HasPrefix(f.read(filepath.Join(r.Dir(), "specs", "ENG-1", "issue.md")), "# ENG-1") {
		t.Error("a link was written through")
	}
	if err := r.Check(ctx); err != nil {
		t.Error(err)
	}
	// A folder that leads out stops the stage, and nothing is written there.
	if err := os.RemoveAll(filepath.Join(r.Dir(), "specs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.Dir(), "specs")); err != nil {
		t.Fatal(err)
	}
	if err := r.Prepare(documents()); err == nil {
		t.Error("the documents went where the link leads")
	}
	if got := files(t, outside); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("wrote %v", got)
	}
}

// TestSettings allows what a role needs and denies the rest, by what the
// role may do.
func TestSettings(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.dirs.IssueDir("ENG-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	read := func(stage string) (allow, deny, dirs []string) {
		t.Helper()
		r := f.role(stage, 1)
		if err := r.Prepare(documents()); err != nil {
			t.Fatal(err)
		}
		var s struct {
			Permissions struct {
				Allow, Deny []string
				Dirs        []string `json:"additionalDirectories"`
			}
		}
		if err := json.Unmarshal([]byte(f.read(filepath.Join(r.Dir(), ".claude", "settings.json"))), &s, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Fatal(err)
		}
		return s.Permissions.Allow, s.Permissions.Deny, s.Permissions.Dirs
	}
	has := func(list []string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !slices.Contains(list, w) {
				t.Errorf("no %s in %v", w, list)
			}
		}
	}
	f.cfg.Repos["source"].Check = []string{"sh", "-c", "test -e 'x' && make"}
	repos := "//" + strings.TrimPrefix(filepath.Join(f.dirs.IssueDir("ENG-1"), "repos"), "/") + "/**"
	issue := "//" + strings.TrimPrefix(f.dirs.IssueDir("ENG-1"), "/")
	f.write(filepath.Join(f.dirs.Root, ".claude", "skills", "speckit-plan", "SKILL.md"), "plan\n")
	f.write(filepath.Join(f.dirs.Root, ".specify", "scripts", "bash", "setup-plan.sh"), "#!/bin/sh\n")
	allow, deny, dirs := read("plan")
	has(allow, "Bash(orca orchestration:*)", "Write(specs/**)", "Edit(specs/**)", "Bash(make deps)", `Bash(sh -c 'test -e '\''x'\'' && make')`, "Bash(git diff:*)",
		"Bash(git -C "+f.dirs.RepoDir("ENG-1", "source")+" log:*)", "Skill(speckit-plan)", "Write(.specify/feature.json)",
		"Bash(.specify/scripts/bash/setup-plan.sh:*)", "Bash(bash "+f.role("plan", 1).Dir()+"/.specify/scripts/bash/setup-plan.sh:*)")
	has(deny, "Read(/"+f.dirs.Root+"/**)", "Edit(/"+f.dirs.Root+"/**)", "Read("+issue+"/.flow/**)", "Read("+issue+"/roles/developer/**)",
		"Edit("+issue+"/roles/reviewer/**)", "Read(/"+f.dirs.IssueDir("ENG-2")+"/**)", "Edit("+repos+")", "Write("+repos+")", "Bash(git push:*)", "Bash(gh:*)")
	if slices.Contains(allow, "Edit("+repos+")") || slices.Contains(deny, "Read("+issue+"/roles/planner/**)") || !slices.Equal(dirs, []string{f.dirs.RepoDir("ENG-1", "source")}) {
		t.Errorf("allow %v\ndeny %v\ndirs %v", allow, deny, dirs)
	}
	allow, deny, _ = read("dev")
	has(allow, "Edit("+repos+")", "Write("+repos+")")
	if slices.Contains(deny, "Edit("+repos+")") {
		t.Errorf("deny %v", deny)
	}
}

// TestGuard says what a stage changed that its role may not.
func TestGuard(t *testing.T) {
	f := newFixture(t)
	repo := f.dirs.RepoDir("ENG-1", "source")
	clone := git.Git{Dir: f.dirs.CloneDir(f.cfg, "source")}
	// What was there before the stage is not of it.
	f.write(filepath.Join(repo, "old.txt"), "old\n")
	check := func(r Role, want ...string) {
		t.Helper()
		err := r.Check(ctx)
		switch {
		case len(want) == 0 && err != nil:
			t.Error(err)
		case len(want) > 0 && err == nil:
			t.Errorf("nothing found; want %v", want)
		}
		for _, w := range want {
			if err != nil && !strings.Contains(err.Error(), w) {
				t.Errorf("%v lacks %q", err, w)
			}
		}
	}
	plan := f.role("plan", 1)
	if err := plan.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	// The env of the agent comes and goes with each step.
	f.write(filepath.Join(plan.Dir(), ".claude", "settings.local.json"), `{"env":{"A":"b"}}`)
	check(plan)
	f.write(filepath.Join(repo, "main.go"), "package other\n")
	f.write(filepath.Join(repo, "sub", "new.txt"), "new\n")
	check(plan, "the role planner changed what it may not", "in source: ?? sub/new.txt, M main.go")
	// An attempt that goes on does not make it right.
	if err := plan.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	check(plan, "in source: ?? sub/new.txt, M main.go")
	f.git(repo, "add", ".")
	f.git(repo, "commit", "--quiet", "-m", "sneaky")
	check(plan, "the commit of source")
	if err := plan.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	check(plan, "the commit of source")
	// What a person takes back is no change, nor is a move of the flow to
	// the base, which is on a branch.
	f.git(repo, "checkout", "--quiet", "--detach", "refs/remotes/origin/main")
	f.write(filepath.Join(repo, "old.txt"), "old\n")
	check(plan)
	f.git(repo, "branch", "newer")
	f.git(repo, "checkout", "--quiet", "newer")
	f.git(repo, "commit", "--quiet", "--allow-empty", "-m", "more")
	f.git(repo, "update-ref", "refs/remotes/origin/main", "refs/heads/newer")
	f.git(repo, "checkout", "--quiet", "--detach", "refs/remotes/origin/main")
	f.git(repo, "branch", "-D", "newer")
	if err := plan.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	check(plan)
	// A role that writes code may, but not its settings or other refs.
	dev := f.role("dev", 1)
	if err := dev.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(repo, "main.go"), "package third\n")
	check(dev)
	f.write(filepath.Join(dev.Dir(), ".claude", "settings.json"), `{}`)
	check(dev, ".claude of the role developer")
	if err := dev.Prepare(documents()); err != nil {
		t.Fatal(err)
	}
	if _, err := clone.Run(ctx, "update-ref", "refs/heads/main", "refs/remotes/origin/main"); err != nil {
		t.Fatal(err)
	}
	check(dev, "the refs of source: refs/heads/main")
	// Those that the flow made are its own.
	refs, err := clone.Refs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for ref, commit := range refs {
		if err := f.dirs.keepRef("source", ref, "", commit); err != nil {
			t.Fatal(err)
		}
	}
	check(dev)
	// The clone of a person has refs of theirs.
	f.git("", "-C", clone.Dir, "update-ref", "refs/heads/mine", "refs/remotes/origin/main")
	check(dev, "refs/heads/mine")
	f.cfg.Repos["source"].Path = clone.Dir
	check(dev)
}

func TestKeptOfRoles(t *testing.T) {
	// Each role of an issue has its own.
	f := newFixture(t)
	seen := map[string]bool{}
	for name := range maps.Keys(f.cfg.Roles) {
		r := Role{Dirs: f.dirs, Config: f.cfg, Issue: "ENG-1", Stage: &config.Stage{Name: "x", Role: name}}
		if seen[r.keptFile()] || !strings.HasPrefix(r.keptFile(), f.dirs.OwnDir("ENG-1")) {
			t.Error(r.keptFile())
		}
		seen[r.keptFile()] = true
	}
}
