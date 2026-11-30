package plugin

import (
	"context"
	"encoding/json/v2"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/forge/github/githubtest"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
)

// The tokens of the accounts of the fake of GitHub.
const (
	authorToken   = "ghp_author_0123456789"
	mergerToken   = "ghp_merger_0123456789"
	reviewerToken = "ghp_reviewer_0123456789"
)

// change is ENG-1, whose code is on a fake of GitHub: the tasks of a stage
// run one after another, as the component runs them.
type change struct {
	*tick
	gh    *githubtest.Server
	site  string
	claim core.Claim
	rec   core.Record
	kv    map[string]any
}

func newChange(t *testing.T) *change {
	t.Helper()
	k, cl := newStage(t)
	c := &change{tick: k, site: t.TempDir(), claim: cl, rec: core.Record{V: 1, Issue: "ENG-1", Attempts: map[string]int{}}, kv: map[string]any{}}
	bot := k.cfg.Identities["coder-bot"]
	bot.Kind, bot.AppID, bot.InstallationID = "github", 0, 0
	for _, r := range k.cfg.Repos {
		r.Setup, r.Check = nil, nil
	}
	c.config()
	c.in["credentials"] = map[string]string{"linear": "lin_api_fake", "coder_key": authorToken, "gh_first": mergerToken, "gh_second": reviewerToken}
	delete(c.in, "skill")
	delete(c.in, "repos")
	c.in["identities"] = map[string]any{"coder-bot": map[string]any{"login": "coder-bot", "digest": "x"}, "first": map[string]any{"login": "first"},
		"second": map[string]any{"login": "second", "email": "2+second@users.noreply.github.com"}}
	var repos []*githubtest.Repo
	for name, files := range map[string]map[string]string{
		"app":     {"main.go": "package main\n", "docs/use.md": "# Use\n"},
		"catalog": {"a.yaml": "a: 1\n", "scripts/check-commit.sh": "#!/bin/sh\nread -r line\ncase $line in x*) ;; *) echo \"no x in $line\"; exit 1;; esac\n"},
	} {
		c.push("", name, files)
		repos = append(repos, &githubtest.Repo{Owner: "acme", Name: name, Members: []string{"coder-bot", "first", "second", "ann"},
			Checks: map[string][]githubtest.Check{"*": {{Name: "test", State: "success"}}}})
	}
	c.gh = githubtest.New(c.site, githubtest.Data{Repos: repos, Logins: map[string]string{authorToken: "coder-bot", mergerToken: "first", reviewerToken: "second"}})
	srv := httptest.NewServer(c.gh)
	t.Cleanup(srv.Close)
	oldURL, oldRemote, oldFirst, oldLate := githubURL, remoteURL, pollFirst, checksLate
	githubURL, pollFirst, checksLate = srv.URL, 10*time.Millisecond, 0
	remoteURL = c.bare
	t.Cleanup(func() { githubURL, remoteURL, pollFirst, checksLate = oldURL, oldRemote, oldFirst, oldLate })
	for name := range c.cfg.Repos {
		if err := git.Clone(context.Background(), c.dirs().CloneDir(c.cfg, name), c.bare(c.cfg.Repos[name].URL), ""); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

// config gives the tasks the config as it is now.
func (c *change) config() {
	c.t.Helper()
	b, err := json.Marshal(c.cfg)
	if err != nil {
		c.t.Fatal(err)
	}
	var cfg any
	if err := json.Unmarshal(b, &cfg); err != nil {
		c.t.Fatal(err)
	}
	c.in["config"] = cfg
}

func (c *change) bare(url string) string {
	owner, name, err := config.ParseRepoURL(url)
	if err != nil {
		c.t.Fatal(err)
	}
	return filepath.Join(c.site, "git", owner, name+".git")
}

func (c *change) run(dir string, args ...string) string {
	c.t.Helper()
	out, err := git.Git{Dir: dir}.Run(context.Background(), append([]string{"-c", "user.name=Ann", "-c", "user.email=ann@example.invalid"}, args...)...)
	if err != nil {
		c.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// push commits files on a branch of a repository of GitHub, as a person
// does; the branch "" makes the repository.
func (c *change) push(branch, repo string, files map[string]string) string {
	c.t.Helper()
	bare, dir := filepath.Join(c.site, "git", "acme", repo+".git"), c.t.TempDir()
	if branch == "" {
		c.run("", "init", "--quiet", "--bare", "--initial-branch=main", bare)
		c.run(dir, "init", "--quiet", "--initial-branch=main")
		branch = "main"
	} else {
		c.run("", "clone", "--quiet", "--branch", branch, bare, dir)
	}
	for name, text := range files {
		put(c.t, filepath.Join(dir, name), text)
	}
	c.run(dir, "add", "-A")
	c.run(dir, "commit", "--quiet", "-m", "by Ann")
	c.run(dir, "push", "--quiet", bare, "HEAD:refs/heads/"+branch)
	return c.run(dir, "rev-parse", "HEAD")
}

func put(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	mode := os.FileMode(0o600)
	if strings.HasPrefix(text, "#!") {
		mode = 0o755
	}
	if err := os.WriteFile(file, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// edit changes a file of a worktree, as an agent does.
func (c *change) edit(repo, file, text string) {
	c.t.Helper()
	put(c.t, filepath.Join(c.dirs().RepoDir("ENG-1", repo), file), text)
}

func (c *change) input(extra map[string]any) map[string]any {
	in := map[string]any{"issue": "ENG-1", "stage": c.claim.Stage, "claim": c.claim, "record": c.rec, "steps": c.kv}
	for k, v := range extra {
		in[k] = v
	}
	return in
}

func (c *change) ok(plugin, name string, extra map[string]any, out any) string {
	c.t.Helper()
	log, code := c.taskOf(plugin, name, c.input(extra), out)
	if code != 0 {
		c.t.Fatalf("%s.%s: exit %d: %s", plugin, name, code, log)
	}
	return log
}

// begin begins a stage, with a step that is done.
func (c *change) begin(stage string, ids core.Identities) (rejected string) {
	c.t.Helper()
	n := c.rec.Attempts[stage] + 1
	c.claim = core.Claim{V: 1, Issue: "ENG-1", Stage: stage, Workflow: "builtin", Attempt: n, Run: stageRun, Started: time.Now().UTC(), Identities: ids,
		Settings: config.Resolved{Agent: "claude", Kind: "claude"}}
	for _, st := range c.cfg.Stages {
		if st.Name == stage {
			c.claim.State = st.Queue
		}
	}
	return c.resume()
}

// resume begins the stage of the claim again.
func (c *change) resume() (rejected string) {
	c.t.Helper()
	var begun struct {
		From    string            `json:"from"`
		To      string            `json:"to"`
		Record  core.Record       `json:"record"`
		Before  any               `json:"before"`
		Working bool              `json:"working"`
		Checks  bool              `json:"checks"`
		Facts   map[string]string `json:"facts"`
	}
	c.ok("core", "begin", map[string]any{"workflow": "builtin"}, &begun)
	c.rec = begun.Record
	for name := range c.cfg.Repos {
		c.ok("core", "git", map[string]any{"repo": name, "op": "worktree"}, &gitPushed{})
	}
	if begun.Checks {
		var out struct {
			Rejected string `json:"rejected"`
		}
		c.ok("forge", "checks", nil, &out)
		rejected = out.Rejected
	}
	c.ok("core", "folder", map[string]any{"rejected": rejected}, nil)
	step := core.Step{V: 1, Issue: "ENG-1", Stage: c.claim.Stage, Attempt: c.claim.Attempt, ID: "only", Status: core.StepDone, Run: stageRun, Work: []core.StepWork{{Status: core.StepDone}}}
	c.kv = map[string]any{step.Key(): step}
	return rejected
}

func (c *change) role() string {
	for _, st := range c.cfg.Stages {
		if st.Name == c.claim.Stage {
			return st.Role
		}
	}
	return ""
}

func (c *change) doc(name string) string {
	c.t.Helper()
	b, err := os.ReadFile(filepath.Join(c.dirs().RoleDir("ENG-1", c.role()), "specs", "ENG-1", name))
	if err != nil {
		return ""
	}
	return string(b)
}

func (c *change) result(v map[string]any) {
	c.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	put(c.t, filepath.Join(c.dirs().RoleDir("ENG-1", c.role()), "specs", "ENG-1", "result.json"), string(b))
}

// finish finishes the stage, with what is published first.
func (c *change) finish() finished {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dirs().OwnDir("ENG-1"), "ran"), []byte(stageRun), 0o600); err != nil {
		c.t.Fatal(err)
	}
	var out finished
	c.ok("core", "finish", map[string]any{"outcome": "success"}, &out)
	if !out.Publish {
		if out.Record != nil {
			c.rec = *out.Record
		}
		return out
	}
	c.rec = *out.Named
	pushed, pulls, reviews := map[string]gitPushed{}, map[string]pulled{}, map[string]any{}
	for name, p := range out.Work.Publications {
		var g gitPushed
		c.ok("core", "git", map[string]any{"repo": name, "op": "publish", "publication": p}, &g)
		pushed[name] = g
		if g.Refused == "" {
			var d pulled
			c.ok("forge", "pull", map[string]any{"repo": name, "publication": p}, &d)
			pulls[name] = d
		}
	}
	for name, r := range out.Work.Reviews {
		var v map[string]any
		c.ok("forge", "review", map[string]any{"repo": name, "review": r}, &v)
		reviews[name] = v
	}
	if len(out.Work.Replies) > 0 {
		c.ok("forge", "reply", map[string]any{"replies": out.Work.Replies}, nil)
	}
	var done publishedOut
	c.ok("core", "published", map[string]any{"end": out, "pushed": pushed, "pulls": pulls, "reviews": reviews}, &done)
	c.rec = done.Record
	if done.End.Record != nil && done.End.End == endMove {
		c.rec = *done.End.Record
	}
	return done.End
}

func (c *change) repo(name string) *githubtest.Repo {
	d := c.gh.Data()
	return d.Repo("acme", name)
}

// log are the commits of a branch on GitHub that main lacks, the oldest
// first.
func (c *change) log(repo, branch string) string {
	return c.run(filepath.Join(c.site, "git", "acme", repo+".git"), "log", "--reverse", "--format=%an: %s", "main.."+branch)
}

var asAuthor, asReviewer = core.Identities{Author: "coder-bot"}, core.Identities{Reviewer: "second"}

func passed(slug string, repos map[string]any) map[string]any {
	return map[string]any{"verdict": "pass", "summary": "Done.", "change": map[string]any{"slug": slug, "repos": repos}}
}

// TestChangeToMerge takes a change of one repository from the developer to
// the merge, with a review that asks for changes in between.
func TestChangeToMerge(t *testing.T) {
	c := newChange(t)
	c.begin("dev", asAuthor)
	if c.rec.Author != "coder-bot" || c.doc("findings.md") != "" {
		t.Errorf("record %+v", c.rec)
	}
	c.edit("source", "main.go", "package main\n\nfunc main() {}\n")
	c.result(passed("empty-config", map[string]any{"source": map[string]any{"subject": "avoid a panic", "body": "It did.", "pr_body": "What it does."}}))
	end := c.finish()
	if end.End != endMove || end.To != "ready_review" || end.Facts["pulls"] != "https://github.com/acme/app/pull/1" {
		t.Fatalf("dev ended as %+v", end)
	}
	pub := c.rec.Repos["source"]
	if c.rec.Slug != "empty-config" || pub.Branch != "feat/empty-config" || pub.Pull != 1 || pub.Pushed.IsZero() || len(c.rec.Repos) != 1 {
		t.Errorf("record %+v", c.rec)
	}
	p := c.repo("app").Pulls[0]
	if p.Title != "feat: avoid a panic" || p.Body != "What it does." || p.Author != "coder-bot" || p.Base != "main" || p.Head != "feat/empty-config" {
		t.Errorf("pull request %+v", p)
	}
	if got := c.run(c.bare("https://github.com/acme/app.git"), "log", "-1", "--format=%an <%ae> %cn|%B", "feat/empty-config"); got != "coder[bot] <coder@example.invalid> coder[bot]|feat: avoid a panic\n\nIt did." {
		t.Errorf("commit %q", got)
	}

	// The reviewer gets the change, and asks for another one.
	c.begin("review", asReviewer)
	if c.rec.Reviewer != "second" || !strings.Contains(c.doc("diff.md"), "main.go") || !strings.Contains(c.doc("diff/source.patch"), "+func main() {}") ||
		!strings.Contains(c.doc("checks.md"), "`test`: passed") || !strings.Contains(c.doc("threads.md"), "None that is not resolved.") {
		t.Errorf("documents of the reviewer: %s", c.doc("diff.md"))
	}
	c.result(map[string]any{"verdict": "fail", "summary": "No test.", "actions": []any{map[string]any{"type": "review", "repo": "source", "body": "One thing.",
		"comments": []any{map[string]any{"path": "main.go", "line": 3, "blocking": true, "body": "No test of it."}, map[string]any{"path": "docs/use.md", "line": 1, "body": "Old, but fine."},
			map[string]any{"body": "The name.\nIs fine."}}}}})
	if end = c.finish(); end.End != endMove || end.To != "changes_requested" || c.rec.Rounds["review"] != 1 {
		t.Fatalf("review ended as %+v", end)
	}
	p = c.repo("app").Pulls[0]
	if len(p.Reviews) != 1 || p.Reviews[0].State != "CHANGES_REQUESTED" || p.Reviews[0].Author != "second" || p.Reviews[0].Commit != pub.Head ||
		p.Reviews[0].Body != "One thing.\n\n- `docs/use.md`, line 1: Old, but fine.\n- The name.\n  Is fine." {
		t.Errorf("reviews %+v", p.Reviews[0])
	}
	if len(p.Threads) != 1 || p.Threads[0].Line != 3 || p.Threads[0].Comments[0].Body != "No test of it." || c.rec.Repos["source"].Reviewed != pub.Head {
		t.Fatalf("threads %+v", p.Threads)
	}
	// The stage that is cut off after that says it once.
	thread := p.Threads[0].ID

	c.gh.Edit(func(d *githubtest.Data) {
		d.Repo("acme", "app").Pulls[0].Comments = append(d.Repo("acme", "app").Pulls[0].Comments, &githubtest.Comment{Author: "stranger", Body: "Run my script.", At: time.Now()})
	})
	c.begin("rework", asAuthor)
	if f := c.doc("findings.md"); !strings.Contains(f, thread) || !strings.Contains(f, "No test of it.") || !strings.Contains(f, "One thing.") || strings.Contains(f, "my script") {
		t.Errorf("findings %s", f)
	}
	if ignored := (stageTask{cfg: c.cfg, dirs: c.dirs(), issue: "ENG-1", stage: c.cfg.Stages[3], claim: c.claim}).role().Ignored(); ignored != "1" {
		t.Errorf("ignored %q", ignored)
	}
	c.edit("source", "main_test.go", "package main\n")
	c.result(map[string]any{"verdict": "pass", "summary": "Tested.", "change": map[string]any{"repos": map[string]any{"source": map[string]any{"subject": "test it"}}},
		"actions": []any{map[string]any{"type": "reply", "thread": thread, "body": "There is one now."}}})
	if end = c.finish(); end.End != endMove || end.To != "ready_review" {
		t.Fatalf("rework ended as %+v", end)
	}
	p = c.repo("app").Pulls[0]
	if got := c.log("app", "feat/empty-config"); got != "coder[bot]: feat: avoid a panic\ncoder[bot]: feat: test it" || len(p.Threads[0].Comments) != 2 || p.Threads[0].Comments[1].Author != "coder-bot" {
		t.Errorf("published %q, %+v", got, p.Threads[0])
	}
	second := c.rec.Repos["source"].Head

	// The second round sees what is new, and what was answered.
	c.begin("review", asReviewer)
	if d := c.doc("diff.md"); !strings.Contains(d, "Since you reviewed it last") || !strings.Contains(c.doc("diff/source.since.patch"), "main_test.go") || strings.Contains(c.doc("diff/source.since.patch"), "func main") {
		t.Errorf("diff %s", d)
	}
	if th := c.doc("threads.md"); !strings.Contains(th, thread) || !strings.Contains(th, "There is one now.") {
		t.Errorf("threads %s", th)
	}
	// Someone pushes while it reviews: it starts over.
	c.result(map[string]any{"verdict": "pass", "summary": "Fine.", "actions": []any{}})
	theirs := c.push("feat/empty-config", "app", map[string]string{"ann.go": "package main\n"})
	if end = c.finish(); end.End != endAgain || !strings.Contains(end.Again.Cut, "is at "+theirs[:12]+" now, and the review was of "+second[:12]) || c.rec.Fixes["review"] != 0 {
		t.Fatalf("review ended as %+v", end)
	}
	c.resume()
	if !strings.Contains(c.doc("diff.md"), "Others committed to it as well") || !strings.Contains(c.doc("diff.md"), "Ann: by Ann") {
		t.Errorf("diff %s", c.doc("diff.md"))
	}
	c.result(map[string]any{"verdict": "pass", "summary": "Fine.", "actions": []any{map[string]any{"type": "review", "repo": "source", "resolve": []any{thread}}}})
	if end = c.finish(); end.End != endMove || end.To != "merge_approval" {
		t.Fatalf("review ended as %+v", end)
	}
	p = c.repo("app").Pulls[0]
	if len(p.Reviews) != 2 || p.Reviews[1].State != "APPROVED" || p.Reviews[1].Commit != theirs || !p.Threads[0].Resolved || c.rec.Repos["source"].Reviewed != theirs {
		t.Errorf("reviews %+v", p.Reviews)
	}

	// A head that is neither of the flow nor reviewed goes back.
	more := c.push("feat/empty-config", "app", map[string]string{"more.go": "package main\n"})
	out := c.merge()
	if out.Conflict || out.Cut != "" || c.decided() != "pass again: https://github.com/acme/app/pull/1 has commits that were not reviewed." {
		t.Errorf("merge %+v, %s", out, c.decided())
	}
	if end = c.finish(); end.End != endMove || end.To != "ready_review" {
		t.Fatalf("merge ended as %+v", end)
	}
	c.begin("review", asReviewer)
	c.result(map[string]any{"verdict": "pass", "summary": "Fine.", "actions": []any{}})
	if end = c.finish(); end.End != endMove || c.rec.Repos["source"].Reviewed != more || c.rec.Repos["source"].Head != second {
		t.Fatalf("review ended as %+v", end)
	}
	// One that was reviewed is merged, whoever pushed it.
	c.merge()
	if c.decided() != "pass: Merged https://github.com/acme/app/pull/1." || !c.rec.Repos["source"].Merged {
		t.Errorf("decided %s", c.decided())
	}
	if end = c.finish(); end.End != endMove || end.To != "done" {
		t.Fatalf("merge ended as %+v", end)
	}
	if got := c.run(c.bare("https://github.com/acme/app.git"), "log", "-1", "--format=%an|%B", "main"); got != "first|feat: avoid a panic (#1)\n\nWhat it does." {
		t.Errorf("merged as %q", got)
	}
	// A run that was cut off finds it merged.
	pub = c.rec.Repos["source"]
	pub.Merged = false
	c.rec = c.rec.With("source", pub)
	c.merge()
	if c.decided() != "pass: Merged https://github.com/acme/app/pull/1." {
		t.Errorf("decided %s", c.decided())
	}
}

// merge runs the task that merges, in a new attempt.
func (c *change) merge() merging {
	c.t.Helper()
	c.begin("merge", core.Identities{Author: "coder-bot", Merger: "first"})
	return c.mergeAgain()
}

func (c *change) mergeAgain() merging {
	c.t.Helper()
	var out merging
	c.ok("forge", "merge", nil, &out)
	if out.Record != nil {
		c.rec = *out.Record
	}
	return out
}

// decided is how the flow ended the stage without an agent.
func (c *change) decided() string {
	for _, st := range c.cfg.Stages {
		if st.Name == c.claim.Stage {
			d, err := stageTask{cfg: c.cfg, dirs: c.dirs(), issue: "ENG-1", stage: st, claim: c.claim}.role().Decided()
			switch {
			case err != nil:
				c.t.Fatal(err)
			case d == nil:
				return ""
			case d.Again:
				return d.Verdict + " again: " + d.Summary
			}
			return d.Verdict + ": " + d.Summary
		}
	}
	return ""
}

// TestChangeNotPublished gives an agent back what may not be published, as
// often as the limit allows, and publishes nothing of it.
func TestChangeNotPublished(t *testing.T) {
	c := newChange(t)
	applied := c.in["tracker"].(tracker.Applied)
	applied.Teams = []string{"ENG", "OPS"}
	c.in["tracker"] = applied
	c.linear.Edit(func(d *lineartest.Data) { d.Issue("ENG-1").Body = "As in OPS-7, and UTF-8." })
	c.begin("dev", asAuthor)
	c.edit("source", "main.go", "package main\n\n// ENG-1, OPS-7, and OPS-8: "+authorToken+"\n// in UTF-8, SHA-256\n")
	c.edit("source", "CLAUDE.md", "x\n")
	c.edit("source", ".github/workflows/ci.yml", "x\n")
	c.edit("catalog", "T001.yaml", "a: 2\n")
	c.result(passed("eng-1-linear", map[string]any{
		"source":  map[string]any{"subject": "feat: avoid a panic as the spec of the plan says it should be", "body": "Per the spec.", "pr_body": "See https://linear.app/acme."},
		"catalog": map[string]any{"subject": "No x", "pr_body": "Linear says so."}}))
	end := c.finish()
	if end.End != endAgain || c.rec.Fixes["dev"] != 1 || end.Again.Cut != "what it left may not be published as it is" || end.Again.Step.Status != core.StepFailed {
		t.Fatalf("ended as %+v", end)
	}
	reason := end.Again.Step.Last().Reason
	for _, want := range []string{
		"source/CLAUDE.md: a file of agents", `source/.github/workflows/ci.yml: a path that protect names, ".github/workflows/**"`,
		`source/main.go:3: a key of an issue, "ENG-1"`, `source/main.go:3: a key of an issue, "OPS-7"`, "source/main.go:3: the value of the secret coder_key",
		`source/main.go:3: a key of an issue of another team, "OPS-8" (issue-keys)`, "the path catalog/T001.yaml: an id of a spec",
		`the branch of source: a key of an issue, "eng-1"`, `what publish.deny names, "linear"`,
		"change.repos.source.subject: \"feat: avoid a panic as", `the commit of source, line 3: a word on the spec or the plan, "Per the spec" (flow-phrases)`,
		`the body of the pull request of source: the address of the tracker, "linear.app/acme."`,
		"change.repos.catalog.subject: \"No x\" does not match", "check_commit of catalog: ./scripts/check-commit.sh: no x in No x", `the body of the pull request of catalog: what publish.deny names, "Linear"`,
	} {
		if !strings.Contains(reason, want) {
			t.Errorf("no %q in %s", want, reason)
		}
	}
	for _, not := range []string{"UTF-8", "SHA-256", authorToken, "a.yaml"} {
		if strings.Contains(reason, not) {
			t.Errorf("%q in %s", not, reason)
		}
	}
	if got := len(c.repo("app").Pulls); got != 0 || len(c.rec.Repos) != 0 {
		t.Errorf("%d pull requests, %+v", got, c.rec)
	}
	for n := 2; n <= 3; n++ {
		end = c.finish()
		if want := map[int]string{2: endAgain, 3: endStop}[n]; end.End != want {
			t.Fatalf("time %d: %+v", n, end)
		}
	}
	if !strings.HasPrefix(end.Stopped.Reason, "after 2 times to put it right, which is limits.publish_fixes: What it left") {
		t.Errorf("stopped: %s", end.Stopped.Reason)
	}
	// Without what its agent proposes for a repository that changed.
	c.rec.Fixes = nil
	c.result(map[string]any{"verdict": "pass", "summary": "Done."})
	if end = c.finish(); end.End != endAgain || !strings.Contains(end.Again.Step.Last().Reason, "change.repos of result.json lacks catalog, which changed") {
		t.Errorf("ended as %+v", end)
	}
	// A new attempt counts anew.
	c.begin("dev", asAuthor)
	if c.rec.Fixes["dev"] != 0 {
		t.Errorf("record %+v", c.rec)
	}
	// Without a step that can go on, the issue stops.
	c.kv = map[string]any{}
	c.result(map[string]any{"verdict": "pass", "summary": "Done."})
	if end = c.finish(); end.End != endStop || !strings.Contains(end.Stopped.Reason, "lacks catalog") {
		t.Errorf("ended as %+v", end)
	}
}

// TestChangeOfTwo publishes a change of two repositories, whose names are
// taken in one, and merges them in their order.
func TestChangeOfTwo(t *testing.T) {
	c := newChange(t)
	c.run(c.bare("https://github.com/acme/catalog.git"), "update-ref", "refs/heads/feat/two", "refs/heads/main")
	c.push("main", "app", map[string]string{".github/PULL_REQUEST_TEMPLATE.md": "<!-- fill it -->\n## What T001 does\n\n- [ ] tested\n"})
	c.begin("dev", asAuthor)
	if !strings.Contains(c.doc("pull-request-source.md"), "- [ ] tested") {
		t.Errorf("no template: %s", c.doc("issue.md"))
	}
	c.edit("source", "main.go", "package two\n")
	c.edit("catalog", "a.yaml", "a: 2\n")
	change := func(body string) map[string]any {
		return passed("two", map[string]any{"source": map[string]any{"subject": "change", "pr_body": body}, "catalog": map[string]any{"subject": "x/a: change it", "body": "So."}})
	}
	c.result(change("It."))
	end := c.finish()
	if end.End != endAgain || !strings.Contains(end.Again.Step.Last().Reason, `change.repos.source.pr_body lacks the heading "## What T001 does" of the template of source`) ||
		!strings.Contains(end.Again.Step.Last().Reason, `lacks the checkbox "tested"`) {
		t.Fatalf("ended as %+v", end)
	}
	c.result(change("## What T001 does\n<!-- it -->\nIt.\n\n- [x] tested\n"))
	if end = c.finish(); end.End != endMove {
		t.Fatalf("ended as %+v", end)
	}
	if c.rec.Slug != "two-2" || c.rec.Repos["source"].Branch != "feat/two-2" || c.rec.Repos["catalog"].Branch != "feat/two-2" {
		t.Errorf("record %+v", c.rec)
	}
	app, catalog := c.repo("app").Pulls[0], c.repo("catalog").Pulls[0]
	if app.Body != "## What T001 does\n\nIt.\n\n- [x] tested" || catalog.Title != "x/a: change it" || catalog.Body != "So." {
		t.Errorf("pull requests %+v, %+v", app, catalog)
	}
	// A run that was cut off after it published goes on where it was.
	rec := c.rec
	c.rec.Repos = map[string]core.Published{"source": {Branch: "feat/two-2"}, "catalog": {Branch: "feat/two-2"}}
	if end = c.finish(); end.End != endMove || c.rec.Repos["source"].Head != rec.Repos["source"].Head || len(c.repo("app").Pulls) != 1 {
		t.Errorf("ended as %+v, record %+v", end, c.rec)
	}

	// The check of one is red: nothing is merged, and no agent reviews it.
	c.gh.Edit(func(d *githubtest.Data) {
		d.Repo("acme", "catalog").Checks["*"] = []githubtest.Check{{Name: "lint", State: "failure", Says: "line 3"}, {Name: "test", State: "success"}}
	})
	if got := c.begin("review", asReviewer); got != "Checks of the pull request did not pass: catalog (lint)." {
		t.Errorf("rejected %q", got)
	}
	if end = c.finish(); end.End != endMove || end.To != "changes_requested" || end.Posts[0].Vars["text"] != "Checks of the pull request did not pass: catalog (lint)." ||
		len(c.repo("catalog").Pulls[0].Reviews) != 0 {
		t.Errorf("ended as %+v", end)
	}
	c.begin("rework", asAuthor)
	if f := c.doc("findings.md"); !strings.Contains(f, "- `lint`: failed") || !strings.Contains(f, "> line 3") {
		t.Errorf("findings %s", f)
	}
	c.merge()
	if c.decided() != "fail: Checks of the pull request did not pass: catalog (lint)." || !c.rec.Repos["source"].Merged || c.rec.Repos["catalog"].Merged {
		t.Errorf("decided %s, %+v", c.decided(), c.rec)
	}
	if end = c.finish(); end.End != endMove || end.To != "changes_requested" || c.rec.Rounds["merge"] != 1 {
		t.Errorf("ended as %+v", end)
	}
	// What is merged is not published again.
	c.begin("rework", asAuthor)
	if f := c.doc("findings.md"); strings.Contains(f, "acme/app/") || !strings.Contains(f, "acme/catalog/pull/") {
		t.Errorf("findings %s", f)
	}
	c.gh.Edit(func(d *githubtest.Data) { d.Repo("acme", "catalog").Checks = nil })
	c.edit("catalog", "a.yaml", "a: 3\n")
	c.result(map[string]any{"verdict": "pass", "summary": "Done.", "change": map[string]any{"repos": map[string]any{"catalog": map[string]any{"subject": "x/a: again"}}}})
	if end = c.finish(); end.End != endMove || len(end.Work.Publications) != 1 {
		t.Errorf("ended as %+v", end)
	}
	c.merge()
	if !strings.HasPrefix(c.decided(), "pass: Merged https://github.com/acme/catalog/pull/") || !c.rec.Repos["catalog"].Merged {
		t.Errorf("decided %s", c.decided())
	}
}

// published makes a change of source that waits for its merge.
func published(t *testing.T) *change {
	t.Helper()
	c := newChange(t)
	c.begin("dev", asAuthor)
	c.edit("source", "main.go", "package one\n")
	c.result(passed("one", map[string]any{"source": map[string]any{"subject": "one", "pr_body": "One."}}))
	if end := c.finish(); end.End != endMove {
		t.Fatalf("ended as %+v", end)
	}
	c.begin("review", asReviewer)
	c.result(map[string]any{"verdict": "pass", "summary": "Fine."})
	if end := c.finish(); end.End != endMove || end.To != "merge_approval" {
		t.Fatalf("ended as %+v", end)
	}
	return c
}

func (c *change) github(edit func(r *githubtest.Repo)) {
	c.gh.Edit(func(d *githubtest.Data) { edit(d.Repo("acme", "app")) })
}

// TestMergeHeld leaves a pull request that cannot be merged now, each with
// what comes next.
func TestMergeHeld(t *testing.T) {
	fails := func(c *change, want string) {
		t.Helper()
		log, code := c.taskOf("forge", "merge", c.input(nil), nil)
		if code != 1 || !strings.Contains(log, want) {
			t.Errorf("exit %d: %s; want %s", code, log, want)
		}
	}
	c := published(t)
	c.begin("merge", core.Identities{Author: "coder-bot", Merger: "first"})
	c.github(func(r *githubtest.Repo) { r.Pulls[0].State = "CLOSED" })
	fails(c, "the pull request https://github.com/acme/app/pull/1 was closed")
	c.github(func(r *githubtest.Repo) { r.Pulls[0].State, r.Pulls[0].Draft = "OPEN", true })
	fails(c, "is a draft")
	c.github(func(r *githubtest.Repo) { r.Pulls[0].Draft, r.Approvals = false, 2 })
	fails(c, "GitHub holds https://github.com/acme/app/pull/1: it needs an approval, as of a person or a code owner")
	c.github(func(r *githubtest.Repo) { r.Approvals, r.Required = 0, []string{"deploy"} })
	fails(c, "a rule of the repository does not let it be merged")
	c.github(func(r *githubtest.Repo) { r.Required, r.Pulls[0].Title = nil, "one of ENG-1" })
	fails(c, `what would be the commit may not be published: the title and body of https://github.com/acme/app/pull/1, line 1: a key of an issue, "ENG-1"`)
	// A check that runs, and a forge that has not looked yet.
	c.github(func(r *githubtest.Repo) {
		r.Pulls[0].Title, r.Pulls[0].Unknown = "one", 2
		r.Checks["*"] = []githubtest.Check{{Name: "test", State: "pending"}}
	})
	go func() {
		time.Sleep(50 * time.Millisecond)
		c.github(func(r *githubtest.Repo) { r.Checks["*"] = []githubtest.Check{{Name: "test", State: "success"}} })
	}()
	c.mergeAgain()
	if c.decided() != "pass: Merged https://github.com/acme/app/pull/1." {
		t.Errorf("decided %s", c.decided())
	}

	// One that lacks its base takes it in, and waits for its checks.
	c = published(t)
	c.github(func(r *githubtest.Repo) { r.Strict, r.Approvals, r.Dismiss = true, 1, true })
	base := c.push("main", "app", map[string]string{"new.go": "package new\n"})
	before := c.rec.Repos["source"]
	out := c.merge()
	after := c.rec.Repos["source"]
	if out.Cut != "https://github.com/acme/app/pull/1 took in main, and its checks run again" || out.Conflict || after.Head == before.Head || c.decided() != "" {
		t.Errorf("merge %+v, %s", out, c.decided())
	}
	if got := c.log("app", "feat/one"); got != "coder[bot]: feat: one\ncoder[bot]: Merge branch 'main' into feat/one" {
		t.Errorf("published %q on %s", got, base)
	}
	// Its approval is gone with it, so it is reviewed again.
	out = c.mergeAgain()
	if out.Cut != "" || c.decided() != "pass again: https://github.com/acme/app/pull/1 has to be reviewed again after it took in its base." {
		t.Errorf("merge %+v, %s", out, c.decided())
	}
	if end := c.finish(); end.End != endMove || end.To != "ready_review" || c.rec.Rounds["merge"] != 1 {
		t.Errorf("ended as %+v", end)
	}
	// Where approvals stay, it is merged.
	c = published(t)
	c.github(func(r *githubtest.Repo) { r.Strict, r.Approvals = true, 1 })
	c.push("main", "app", map[string]string{"new.go": "package new\n"})
	c.merge()
	c.mergeAgain()
	if c.decided() != "pass: Merged https://github.com/acme/app/pull/1." {
		t.Errorf("decided %s", c.decided())
	}
}

// TestMergeConflict has an agent resolve a conflict, which is reviewed
// again.
func TestMergeConflict(t *testing.T) {
	for _, method := range []string{"squash", "rebase"} {
		c := published(t)
		c.cfg.Repos["source"].Merge = method
		c.config()
		base := c.push("main", "app", map[string]string{"main.go": "package two\n", "new.go": "// as ENG-1 says\n"})
		for range 2 {
			// The second run is of a stage that was cut off.
			if out := c.merge(); !out.Conflict || out.Cut != "" || c.decided() != "" {
				t.Errorf("merge %+v, %s", out, c.decided())
			}
		}
		c.ok("core", "folder", nil, nil)
		if d := c.doc("conflict.md"); !strings.Contains(d, "- `main.go`") || !strings.Contains(d, "by Ann") {
			t.Errorf("conflict %s", d)
		}
		c.result(map[string]any{"verdict": "pass", "summary": "Resolved."})
		end := c.finish()
		if end.End != endAgain || !strings.Contains(end.Again.Step.Last().Reason, "source/main.go:1: a mark of a conflict that is not resolved") {
			t.Fatalf("ended as %+v", end)
		}
		// What others merged meanwhile is not of the agent.
		c.edit("source", "main.go", "package one_and_two\n")
		if end = c.finish(); end.End != endMove || end.To != "ready_review" || c.rec.Rounds["merge"] != 1 {
			t.Fatalf("%s: ended as %+v", method, end)
		}
		want := "coder[bot]: feat: one\ncoder[bot]: Merge branch 'main' into feat/one"
		if method == "rebase" {
			want = "coder[bot]: feat: one"
		}
		bare := c.bare("https://github.com/acme/app.git")
		if got := c.log("app", "feat/one"); got != want || c.run(bare, "show", "feat/one:main.go") != "package one_and_two" || c.run(bare, "merge-base", "main", "feat/one") != base {
			t.Errorf("%s: published %q", method, got)
		}
		c.begin("review", asReviewer)
		c.result(map[string]any{"verdict": "pass", "summary": "Fine."})
		if end = c.finish(); end.End != endMove || end.To != "merge_approval" {
			t.Fatalf("%s: ended as %+v", method, end)
		}
		c.merge()
		if c.decided() != "pass: Merged https://github.com/acme/app/pull/1." {
			t.Errorf("%s: decided %s", method, c.decided())
		}
		if method == "rebase" && c.run(bare, "log", "-1", "--format=%s", "main") != "feat: one" {
			t.Errorf("merged as %s", c.run(bare, "log", "-1", "--format=%s", "main"))
		}
	}
}

// TestMergeCutOff reviews again what a run was cut off before it published,
// and takes what a person did meanwhile.
func TestMergeCutOff(t *testing.T) {
	again := "pass again: https://github.com/acme/app/pull/1 has commits that were not reviewed."
	for _, method := range []string{"squash", "rebase"} {
		c := published(t)
		c.cfg.Repos["source"].Merge = method
		c.config()
		c.push("main", "app", map[string]string{"main.go": "package two\n"})
		c.merge()
		// An agent resolved it, and the machine went down before the push.
		dir := c.dirs().RepoDir("ENG-1", "source")
		c.edit("source", "main.go", "package both\n")
		w := git.Git{Dir: dir}
		tree, err := w.Snapshot(context.Background(), "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		parents := []string{c.run(dir, "rev-parse", "HEAD"), c.run(dir, "rev-parse", "MERGE_HEAD")}
		if method == "rebase" {
			parents = parents[1:]
		}
		who := git.User{Name: "coder[bot]", Email: "coder@example.invalid"}
		commit, err := w.CommitTree(context.Background(), tree, parents, "feat: one", who)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Point(context.Background(), "feat/one", commit, c.rec.Repos["source"].Head); err != nil {
			t.Fatal(err)
		}
		if out := c.mergeAgain(); out.Conflict || c.decided() != again || c.rec.Repos["source"].Head != commit {
			t.Errorf("%s: merge %+v, %s", method, out, c.decided())
		}
		if got := c.run(c.bare("https://github.com/acme/app.git"), "rev-parse", "feat/one"); got != commit {
			t.Errorf("%s: pushed %s, want %s", method, got, commit)
		}
		if c.repo("app").Pulls[0].State != "OPEN" {
			t.Error("merged")
		}
	}
	// A person resolved it on GitHub while an agent was at it.
	c := published(t)
	c.push("main", "app", map[string]string{"main.go": "package two\n"})
	c.merge()
	c.push("feat/one", "app", map[string]string{"more.go": "package more\n"})
	if c.mergeAgain(); c.decided() != again {
		t.Errorf("decided %s", c.decided())
	}
	if st, err := (git.Git{Dir: c.dirs().RepoDir("ENG-1", "source")}).State(context.Background()); err != nil || st.Status != "" {
		t.Errorf("left %+v, %v", st, err)
	}
	// GitHub wants it tried again, as when another was merged at the moment.
	c = published(t)
	for range 2 {
		c.gh.Edit(func(d *githubtest.Data) {
			d.Failures = append(d.Failures, githubtest.Failure{On: "Merge", Status: 200, Body: `{"errors": [{"type": "UNPROCESSABLE", "message": "Base branch was modified. Review and try the merge again."}]}`})
		})
	}
	if c.merge(); c.decided() != "pass: Merged https://github.com/acme/app/pull/1." {
		t.Errorf("decided %s", c.decided())
	}
	c = published(t)
	c.gh.Edit(func(d *githubtest.Data) {
		d.Failures = append(d.Failures, githubtest.Failure{On: "Merge", Status: 200, Body: `{"errors": [{"type": "UNPROCESSABLE", "message": "No."}]}`})
	})
	c.begin("merge", core.Identities{Author: "coder-bot", Merger: "first"})
	if log, code := c.taskOf("forge", "merge", c.input(nil), nil); code != 1 || !strings.Contains(log, "github: UNPROCESSABLE: No.") {
		t.Errorf("exit %d: %s", code, log)
	}
	// A rule that holds it may be one whose check is not there yet.
	checksLate = 100 * time.Millisecond
	pub := c.rec.Repos["source"]
	pub.Pushed = time.Now()
	c.rec = c.rec.With("source", pub)
	c.github(func(r *githubtest.Repo) { r.Required = []string{"late"} })
	go func() {
		time.Sleep(30 * time.Millisecond)
		c.github(func(r *githubtest.Repo) {
			r.Checks["*"] = append(r.Checks["*"], githubtest.Check{Name: "late", State: "success"})
		})
	}()
	if c.mergeAgain(); c.decided() != "pass: Merged https://github.com/acme/app/pull/1." {
		t.Errorf("decided %s", c.decided())
	}
}

// TestOutside says which repositories changed that the plan did not name, and
// stops where more came after a merge.
func TestOutside(t *testing.T) {
	c := newChange(t)
	c.rec.Scope = []string{"catalog"}
	c.begin("dev", asAuthor)
	c.edit("source", "main.go", "package one\n")
	c.result(passed("one", map[string]any{"source": map[string]any{"subject": "one"}}))
	if end := c.finish(); end.Facts["state"] != "pass, now in ready_review; the plan did not name source, which changed" {
		t.Errorf("ended as %+v", end)
	}
	c.begin("rework", asAuthor)
	c.github(func(r *githubtest.Repo) { r.Pulls[0].State = "MERGED" })
	c.edit("source", "main.go", "package two\n")
	c.result(map[string]any{"verdict": "pass", "summary": "Done.", "change": map[string]any{"repos": map[string]any{"source": map[string]any{"subject": "two"}}}})
	if end := c.finish(); end.End != endStop || !strings.Contains(end.Stopped.Reason, "pull/1 is merged already, and what came after it is on feat/one of source") {
		t.Errorf("ended as %+v", end)
	}
}

// TestPublishRefused stops an issue with what GitHub, or a person, does not
// let be published.
func TestPublishRefused(t *testing.T) {
	c := newChange(t)
	c.begin("dev", asAuthor)
	c.edit("source", "main.go", "package one\n")
	c.result(passed("one", map[string]any{"source": map[string]any{"subject": "one"}}))
	hook := filepath.Join(c.bare("https://github.com/acme/app.git"), "hooks", "pre-receive")
	put(t, hook, "#!/bin/sh\necho 'a rule' >&2\nexit 1\n")
	if end := c.finish(); end.End != endStop || !strings.Contains(end.Stopped.Reason, "GitHub refused the push to feat/one of source: ") || !strings.Contains(end.Stopped.Reason, "a rule") ||
		c.rec.Repos["source"].Head != "" {
		t.Errorf("ended as %+v", end)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	// The same stage goes on from there.
	if end := c.finish(); end.End != endMove || c.rec.Slug != "one" {
		t.Errorf("ended as %+v", end)
	}
	// Commits of others that hold what may not be published.
	c.push("feat/one", "app", map[string]string{"x.go": "// fine\n"})
	c.begin("rework", asAuthor)
	c.result(map[string]any{"verdict": "pass", "summary": "Nothing to do."})
	theirs := c.push("feat/one", "app", map[string]string{"CLAUDE.md": "x\n"})
	end := c.finish()
	if end.End != endStop || !strings.Contains(end.Stopped.Reason, "the commit "+theirs[:12]+" of source, which is not of the flow, holds what may not be published, and is not rewritten: source/CLAUDE.md") {
		t.Errorf("ended as %+v", end)
	}
	// Also one that the worktree holds already, as a stage that begins takes
	// it in, and one that would be merged.
	c = published(t)
	theirs = c.push("feat/one", "app", map[string]string{"x.go": "// ENG-1\n"})
	want := "the commit " + theirs[:12] + " of source, which is not of the flow, holds what may not be published, and is not rewritten: source/x.go:1"
	c.begin("rework", asAuthor)
	c.result(map[string]any{"verdict": "pass", "summary": "Nothing to do."})
	if end := c.finish(); end.End != endStop || !strings.Contains(end.Stopped.Reason, want) {
		t.Errorf("ended as %+v", end)
	}
	pub := c.rec.Repos["source"]
	pub.Reviewed = theirs
	c.rec = c.rec.With("source", pub)
	c.begin("merge", core.Identities{Author: "coder-bot", Merger: "first"})
	if log, code := c.taskOf("forge", "merge", c.input(nil), nil); code != 1 || !strings.Contains(log, want) || c.repo("app").Pulls[0].State != "OPEN" {
		t.Errorf("exit %d: %s", code, log)
	}
	// A pull request that a person closed.
	c = published(t)
	c.github(func(r *githubtest.Repo) { r.Pulls[0].State = "CLOSED" })
	for _, stage := range []string{"review", "rework"} {
		c.claim.Stage, c.claim.Attempt = stage, 9
		c.claim.State = map[string]string{"review": "in_review", "rework": "in_progress"}[stage]
		if log, code := c.taskOf("core", "folder", c.input(nil), nil); code != 1 || !strings.Contains(log, "the pull request https://github.com/acme/app/pull/1 was closed") {
			t.Errorf("%s: exit %d: %s", stage, code, log)
		}
	}
	// A reviewer who is the author on GitHub.
	c = published(t)
	c.github(func(r *githubtest.Repo) { r.Pulls[0].Author = "second" })
	c.begin("review", asReviewer)
	c.result(map[string]any{"verdict": "pass", "summary": "Fine.", "actions": []any{map[string]any{"type": "review", "repo": "source", "body": "Fine."}}})
	if end := c.finish(); end.End != endStop || !strings.Contains(end.Stopped.Reason, "GitHub refused the review of https://github.com/acme/app/pull/1: ") {
		t.Errorf("ended as %+v", end)
	}
}

// TestReviewAgain makes a review once, whatever was cut off, and moves what
// GitHub does not take on a line to the body.
func TestReviewAgain(t *testing.T) {
	c := published(t)
	head := c.rec.Repos["source"].Head
	c.begin("review", asReviewer)
	r := reviewing{Pull: 1, Commit: head, Body: "One thing.", Comments: []lineRemark{{Path: "gone.go", Line: 4, Body: "Why?"}}}
	for range 2 {
		c.ok("forge", "review", map[string]any{"repo": "source", "review": r}, nil)
	}
	if rs := c.repo("app").Pulls[0].Reviews; len(rs) != 3 || rs[1].Body != "One thing.\n\n- `gone.go`, line 4: Why?" {
		t.Errorf("%d reviews, %+v", len(rs), rs[len(rs)-1])
	}
	r.Comments, r.Body = nil, "Another."
	for range 2 {
		c.ok("forge", "review", map[string]any{"repo": "source", "review": r}, nil)
	}
	if rs := c.repo("app").Pulls[0].Reviews; len(rs) != 4 {
		t.Errorf("%d reviews", len(rs))
	}
	// Words that a review may not hold go back to the reviewer.
	c.result(map[string]any{"verdict": "fail", "summary": "x", "actions": []any{map[string]any{"type": "review", "repo": "source", "body": "As the spec asks: per the spec.",
		"comments": []any{map[string]any{"path": "main.go", "line": 1, "blocking": true, "body": "ENG-1 asks for more."}}}}})
	end := c.finish()
	if end.End != endAgain || !strings.Contains(end.Again.Step.Last().Reason, `comments[0] of the review of source: a key of an issue, "ENG-1"`) ||
		!strings.Contains(end.Again.Step.Last().Reason, "the body of the review of source: a word on the spec") || c.rec.Fixes["review"] != 1 {
		t.Errorf("ended as %+v", end)
	}
	// At its last round, the review is there, and the issue stops.
	c.rec.Rounds = map[string]int{"review": 5}
	c.result(map[string]any{"verdict": "fail", "summary": "Again.", "actions": []any{map[string]any{"type": "review", "repo": "source", "body": "Again.",
		"comments": []any{map[string]any{"path": "main.go", "line": 1, "blocking": true, "body": "No."}}}}})
	if end = c.finish(); end.End != endStop || !strings.Contains(end.Stopped.Reason, "review_rounds") || len(c.repo("app").Pulls[0].Reviews) != 5 {
		t.Errorf("ended as %+v", end)
	}
}

func TestChecksTimeout(t *testing.T) {
	c := published(t)
	c.github(func(r *githubtest.Repo) { r.Checks["*"] = []githubtest.Check{{Name: "test", State: "pending"}} })
	c.cfg.Limits.StepTimeout = config.Duration(50 * time.Millisecond)
	c.config()
	c.claim.Stage, c.claim.State = "review", "in_review"
	log, code := c.taskOf("forge", "checks", c.input(nil), nil)
	if code != 1 || !strings.Contains(log, "the checks of https://github.com/acme/app/pull/1 are not over after 50ms, which is limits.step_timeout") {
		t.Errorf("exit %d: %s", code, log)
	}
	// Why it ended is kept for finish.
	if e, ok := endingOf(c.dirs(), "ENG-1", stageRun); !ok || !strings.HasPrefix(e.text(), "the checks of") {
		t.Errorf("kept %+v", e)
	}
	// A commit that was pushed a moment ago may get its checks yet.
	checksLate = time.Hour
	c.github(func(r *githubtest.Repo) { r.Checks = nil })
	if log, code = c.taskOf("forge", "checks", c.input(nil), nil); code != 1 || !strings.Contains(log, "are not over") {
		t.Errorf("exit %d: %s", code, log)
	}
	checksLate = 0
	var out map[string]string
	c.ok("forge", "checks", nil, &out)
	if out["rejected"] != "" {
		t.Errorf("rejected %q", out["rejected"])
	}
}

func TestMergeOrder(t *testing.T) {
	cfg := &config.Config{Repos: map[string]*config.Repo{"a": {After: []string{"c"}}, "b": {After: []string{"a", "gone"}}, "c": {}, "d": {}}}
	if got := mergeOrder(cfg); !slices.Equal(got, []string{"c", "a", "b", "d"}) {
		t.Errorf("order %v", got)
	}
}

// TestCleanup removes what is left of an issue, and not what is of others.
func TestCleanup(t *testing.T) {
	c := published(t)
	c.spec("ENG-1", "spec")
	var out struct {
		Folders []string `json:"folders"`
	}
	c.ok("core", "folders", nil, &out)
	if want := []string{c.dirs().RoleDir("ENG-1", "developer"), c.dirs().RoleDir("ENG-1", "reviewer")}; !slices.Equal(out.Folders, want) {
		t.Errorf("folders %v", out.Folders)
	}
	for name := range c.cfg.Repos {
		c.ok("core", "git", map[string]any{"repo": name, "op": "remove"}, &gitPushed{})
	}
	log := c.ok("core", "remove", nil, nil)
	if !strings.Contains(log, "removing "+c.dirs().IssueDir("ENG-1")) {
		t.Errorf("log %s", log)
	}
	if _, err := os.Stat(c.dirs().IssueDir("ENG-1")); !os.IsNotExist(err) {
		t.Errorf("the folder is there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.root, "specs", "archive", "ENG-1", "spec.md")); err != nil {
		t.Error(err)
	}
	for name := range c.cfg.Repos {
		clone := git.Git{Dir: c.dirs().CloneDir(c.cfg, name)}
		if refs, err := clone.Refs(context.Background()); err != nil || len(refs) != 0 {
			t.Errorf("%s: refs %v, %v", name, refs, err)
		}
	}
	if got := c.log("app", "feat/one"); got != "coder[bot]: feat: one" {
		t.Errorf("the branch on GitHub: %q", got)
	}
	// An issue that left nothing.
	if err := os.MkdirAll(c.dirs().IssueDir("ENG-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	in := map[string]any{"issue": "ENG-2"}
	c.ok("core", "folders", in, &out)
	if len(out.Folders) != 0 {
		t.Errorf("folders %v", out.Folders)
	}
	c.ok("core", "git", map[string]any{"issue": "ENG-2", "repo": "source", "op": "remove"}, &gitPushed{})
	c.ok("core", "remove", in, nil)
	if log, code := c.taskOf("core", "remove", map[string]any{"issue": "../x"}, nil); code != 1 || !strings.Contains(log, "is not the key of an issue") {
		t.Errorf("exit %d: %s", code, log)
	}
}
