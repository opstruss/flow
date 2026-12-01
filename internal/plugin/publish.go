package plugin

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/forge"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/publish"
	"github.com/opstruss/flow/internal/template"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/workspace"
)

func init() {
	maps.Copy(tasks["core"], map[string]task{"published": corePublished})
}

// outgoing is what a stage publishes.
type outgoing struct {
	// Publications are the changes, and Reviews the reviews, each by the
	// repository.
	Publications map[string]core.Publication `json:"publications"`
	Reviews      map[string]reviewing        `json:"reviews"`
	Replies      []replying                  `json:"replies"`
}

func (o outgoing) empty() bool {
	return len(o.Publications) == 0 && len(o.Reviews) == 0 && len(o.Replies) == 0
}

// proposal is what is to be published, or why it is not.
type proposal struct {
	outgoing
	// record is that of the issue, with the names of its branches.
	record core.Record
	// problems are what the agent has to put right first.
	problems []string
	// redo is why the stage starts over with its agent.
	redo string
	// stop is why the issue stops.
	stop string
}

// bad takes in what was found.
func (o *proposal) bad(found []publish.Found) {
	for _, f := range found {
		o.problems = append(o.problems, f.String())
	}
}

// foundText writes what was found in one line.
func foundText(found []publish.Found) string {
	var parts []string
	for _, f := range found {
		parts = append(parts, f.String())
	}
	return strings.Join(parts, "; ")
}

// checker checks what a stage publishes: the agents of the issue know what
// the documents of their roles name.
func (c *Call) checker(t stageTask) (*publish.Checker, error) {
	var a tracker.Applied
	if err := c.input("tracker", &a); err != nil {
		return nil, err
	}
	teams := slices.Compact(slices.Sorted(slices.Values(append([]string{t.cfg.Tracker.Team}, a.Teams...))))
	credentials, err := c.credentials()
	if err != nil {
		return nil, err
	}
	docs, err := t.role().Documents()
	if err != nil {
		return nil, err
	}
	return publish.New(publish.Input{Config: t.cfg, Teams: teams, Secrets: credentials, Keys: append(publish.KeysIn(docs, teams), t.issue)})
}

// published turns what git says of files into what the checks take, with the
// lines that were there before.
func publishedFiles(files []git.File) (out []publish.File, moved map[string]bool) {
	moved = map[string]bool{}
	for _, f := range files {
		p := publish.File{Path: f.Path, New: f.Status == "A" || f.Status == "R" || f.Status == "C"}
		for _, l := range f.Added() {
			p.Lines = append(p.Lines, publish.Line(l))
		}
		out = append(out, p)
		if f.From != "" {
			out = append(out, publish.File{Path: f.From})
		}
		for _, l := range f.Removed() {
			moved[strings.TrimSpace(l)] = true
		}
	}
	return out, moved
}

// change finds out what a stage publishes of the repositories, and checks
// it.
func (c *Call) change(ctx context.Context, t stageTask, res *core.Result) (proposal, error) {
	o := proposal{outgoing: outgoing{Publications: map[string]core.Publication{}}, record: t.rec}
	var branches map[string]string
	if err := c.input("branches", &branches); err != nil {
		return o, err
	}
	check, err := c.checker(t)
	if err != nil {
		return o, err
	}
	typ, err := t.role().Type()
	if err != nil {
		return o, err
	}
	prefix := core.Prefix(t.cfg, typ)
	clones, works := map[string]workspace.Clone{}, map[string]workspace.Work{}
	names := slices.Sorted(maps.Keys(t.cfg.Repos))
	names = slices.DeleteFunc(names, func(name string) bool { return t.rec.Repos[name].Merged })
	for _, name := range names {
		if clones[name], err = c.clone(ctx, t.cfg, t.dirs, name, branches[name], ""); err != nil {
			return o, err
		}
		if works[name], err = clones[name].Work(ctx, t.issue, t.rec.Repos[name]); err != nil {
			o.stop = err.Error()
			return o, nil
		}
	}
	// Those that changed, or that are published already.
	names = slices.DeleteFunc(names, func(name string) bool {
		return !works[name].Changed && !works[name].Ahead && t.rec.Repos[name].Head == ""
	})
	if len(names) == 0 {
		o.stop = "the stage " + t.stage.Name + " passed, and changed nothing in any repository"
		return o, nil
	}
	proposed := map[string]*core.RepoChange{}
	slug := ""
	if res.Change != nil {
		proposed, slug = res.Change.Repos, res.Change.Slug
	}
	for _, name := range names {
		k := works[name]
		if k.Changed && k.With == "" && proposed[name] == nil {
			o.problems = append(o.problems, "change.repos of result.json lacks "+name+", which changed")
		}
		files, moved := publishedFiles(k.Files)
		o.bad(check.Paths(name, files))
		o.bad(check.Files(name, files, moved))
		for _, p := range k.Nested {
			o.problems = append(o.problems, path.Join(name, p)+": a repository in the repository")
		}
		if k.With != "" {
			o.problems = append(o.problems, marks(name, k.Files)...)
		}
	}
	if o.record, err = c.names(ctx, t, names, clones, slug, prefix); err != nil {
		return o, err
	}
	for _, name := range names {
		k, pub := works[name], o.record.Repos[name]
		p := core.Publication{Branch: pub.Branch, Base: clones[name].Base, Last: pub.Head, Parent: k.Parent, With: k.With}
		o.bad(check.Text(publish.Branch, "the branch of "+name, p.Branch, nil))
		if k.Changed {
			p.Tree = k.Tree
		}
		rc := proposed[name]
		switch {
		case k.With != "":
			if p, err = c.mergePublication(ctx, t, name, p); err != nil {
				return o, err
			}
		case rc != nil:
			if err := c.describe(ctx, t, name, prefix, rc, pub, check, &p, &o); err != nil {
				return o, err
			}
		}
		o.Publications[name] = p
	}
	given, err := t.role().Given()
	if err != nil {
		return o, err
	}
	for i, a := range res.Actions {
		if a.Type == "reply" {
			o.bad(check.Text(publish.Review, fmt.Sprintf("actions[%d] of result.json", i), a.Body, nil))
			o.Replies = append(o.Replies, replying{Repo: given.Threads[a.Thread], Thread: a.Thread, Body: a.Body})
		}
	}
	return o, nil
}

// marks are the files in which a conflict is not resolved.
func marks(name string, files []git.File) []string {
	var left []string
	for _, f := range files {
		for _, l := range f.Added() {
			if strings.HasPrefix(l.Text, "<<<<<<< ") || strings.HasPrefix(l.Text, ">>>>>>> ") {
				left = append(left, fmt.Sprintf("%s:%d: a mark of a conflict that is not resolved", path.Join(name, f.Path), l.N))
			}
		}
	}
	return left
}

// names gives the branches of an issue their names. Those that are published
// keep theirs, and the rest share the slug.
func (c *Call) names(ctx context.Context, t stageTask, repos []string, clones map[string]workspace.Clone, slug, prefix string) (core.Record, error) {
	rec := t.rec
	published := ""
	for _, pub := range rec.Repos {
		published += pub.Head
	}
	if slug = cmp.Or(slug, rec.Slug); slug == "" {
		// The agent named none, which is told to it.
		slug = "change"
	}
	if published == "" || rec.Slug == "" {
		var failed error
		rec.Slug = core.FreeSlug(slug, func(s string) bool {
			for _, name := range repos {
				taken, err := clones[name].Taken(ctx, t.issue, core.BranchName(t.cfg, name, prefix, s))
				if err != nil {
					failed = err
				}
				if taken {
					return true
				}
			}
			return false
		})
		if failed != nil {
			return rec, failed
		}
	}
	for _, name := range repos {
		pub := rec.Repos[name]
		if pub.Head == "" {
			pub.Branch = core.BranchName(t.cfg, name, prefix, rec.Slug)
		}
		rec = rec.With(name, pub)
	}
	return rec, nil
}

// mergePublication is what is published of a conflict that an agent
// resolved.
func (c *Call) mergePublication(ctx context.Context, t stageTask, name string, p core.Publication) (core.Publication, error) {
	p.Message = "Merge branch '" + p.Base + "' into " + p.Branch
	if t.cfg.Repos[name].MergeMethod() != "rebase" {
		return p, nil
	}
	// The branch becomes one commit, which its first one says what it is.
	p.Flat = true
	w := git.Git{Dir: t.dirs.RepoDir(t.issue, name)}
	from, err := w.MergeBase(ctx, "HEAD", p.With)
	if err != nil {
		return p, err
	}
	commits, err := w.Commits(ctx, from, "HEAD")
	if err != nil || len(commits) == 0 {
		return p, err
	}
	p.Message, err = w.Message(ctx, commits[0])
	return p, err
}

// describe writes the commit and the pull request of a change, as the agent
// proposes it, and checks them.
func (c *Call) describe(ctx context.Context, t stageTask, name, prefix string, rc *core.RepoChange, pub core.Published, check *publish.Checker, p *core.Publication, o *proposal) error {
	where := "change.repos." + name
	if problem := core.SubjectProblem(t.cfg, name, prefix, rc.Subject); problem != "" {
		o.problems = append(o.problems, where+".subject: "+problem)
	}
	title := core.Subject(t.cfg, name, prefix, rc.Subject)
	body := strings.TrimSpace(rc.Body)
	templates, err := t.role().Templates(name)
	if err != nil {
		return err
	}
	if p.Message = strings.TrimSpace(title + "\n\n" + body); templates.Commit == "" {
		if p.Message, err = template.Message(t.dirs.Root, "commit", map[string]string{"title": title, "prefix": prefix, "subject": strings.TrimSpace(rc.Subject), "body": body}); err != nil {
			return err
		}
	}
	p.Message = strings.TrimSpace(p.Message)
	if p.Tree != "" {
		o.bad(check.Text(publish.Commit, "the commit of "+name, p.Message, publish.Lines(templates.Commit)))
		refused, err := c.checkCommit(ctx, t, name, p.Message)
		if err != nil {
			return err
		}
		if refused != "" {
			o.problems = append(o.problems, "check_commit of "+name+": "+refused)
		}
	}
	if pub.Pull > 0 {
		return nil
	}
	p.Title = title
	text := cmp.Or(strings.TrimSpace(rc.PRBody), body)
	if templates.Pull != "" {
		for _, lack := range publish.Unfilled(templates.Pull, text) {
			o.problems = append(o.problems, where+".pr_body lacks "+lack+" of the template of "+name)
		}
		p.Body = publish.WithoutComments(text)
	} else if p.Body, err = template.Message(t.dirs.Root, "pr", map[string]string{"title": title, "body": publish.WithoutComments(text)}); err != nil {
		return err
	}
	p.Body = strings.TrimSpace(p.Body)
	o.bad(check.Text(publish.Pull, "the title of the pull request of "+name, p.Title, nil))
	o.bad(check.Text(publish.Pull, "the body of the pull request of "+name, p.Body, publish.Lines(templates.Pull)))
	return nil
}

// reviews are the reviews that a stage makes of the pull requests that it was
// given.
func (c *Call) reviews(ctx context.Context, t stageTask, res *core.Result) (proposal, error) {
	o := proposal{outgoing: outgoing{Reviews: map[string]reviewing{}}, record: t.rec}
	given, err := t.role().Given()
	if err != nil || len(given.Pulls) == 0 {
		return o, err
	}
	check, err := c.checker(t)
	if err != nil {
		return o, err
	}
	f, err := c.forge(ctx, t.cfg, t.claim.Identities.Reviewer)
	if err != nil {
		return o, err
	}
	for _, name := range given.Pulls {
		p, err := t.pull(ctx, f, name, t.rec.Repos[name])
		if err != nil {
			return o, err
		}
		w := git.Git{Dir: t.dirs.RepoDir(t.issue, name)}
		head, err := w.Commit(ctx, "HEAD")
		if err != nil {
			return o, err
		}
		switch {
		case p.State == forge.Merged:
			continue
		case p.State == forge.Closed:
			o.stop = "the pull request " + p.URL + " was closed"
			return o, nil
		case p.Head != head:
			o.redo = fmt.Sprintf("%s is at %.12s now, and the review was of %.12s", p.URL, p.Head, head)
			return o, nil
		}
		from, err := w.MergeBase(ctx, head, "refs/remotes/origin/"+p.Base)
		if err != nil {
			return o, err
		}
		files, err := w.Diff(ctx, from, head, 3)
		if err != nil {
			return o, err
		}
		a := res.ReviewOf(name)
		r := reviewing{Pull: p.Number, Commit: head, Approve: !a.Blocking(), Comments: []lineRemark{}, Resolve: append([]string{}, a.Resolve...)}
		var rest []string
		for i, cm := range a.Comments {
			o.bad(check.Text(publish.Review, fmt.Sprintf("comments[%d] of the review of %s", i, name), cm.Body, nil))
			left := cm.Side == "LEFT"
			if cm.Line > 0 && slices.ContainsFunc(files, func(f git.File) bool { return f.Path == cm.Path && f.Shows(cm.Line, left) }) {
				r.Comments = append(r.Comments, lineRemark{Path: cm.Path, Line: cm.Line, Left: left, Body: strings.TrimSpace(cm.Body)})
			} else {
				rest = append(rest, remarkText(cm.Path, cm.Line, cm.Body))
			}
		}
		o.bad(check.Text(publish.Review, "the body of the review of "+name, a.Body, nil))
		if r.Body, err = reviewBody(t.dirs.Root, a.Body, rest); err != nil {
			return o, err
		}
		o.Reviews[name] = r
	}
	return o, nil
}

// checkOthers says what commits of others may not be published, on the
// branch of an issue in a repository.
func (c *Call) checkOthers(ctx context.Context, t stageTask, name string) func(w git.Git, commits []string) (string, error) {
	return func(w git.Git, commits []string) (string, error) {
		if len(commits) == 0 {
			return "", nil
		}
		check, err := c.checker(t)
		if err != nil {
			return "", err
		}
		for _, commit := range commits {
			message, err := w.Message(ctx, commit)
			if err != nil {
				return "", err
			}
			where := fmt.Sprintf("the commit %.12s of %s", commit, name)
			found := check.Text(publish.Commit, where, message, nil)
			parents, err := w.Parents(ctx, commit)
			if err != nil {
				return "", err
			}
			if len(parents) == 1 {
				files, err := w.Diff(ctx, parents[0], commit, 0)
				if err != nil {
					return "", err
				}
				changed, moved := publishedFiles(files)
				found = append(found, check.Paths(name, changed)...)
				found = append(found, check.Files(name, changed, moved)...)
			}
			if len(found) > 0 {
				return where + ", which is not of the flow, holds what may not be published, and is not rewritten: " + foundText(found), nil
			}
		}
		return "", nil
	}
}

// gitPushed are the outputs of git that are of a push.
type gitPushed struct {
	Head    string `json:"head"`
	Others  int    `json:"others"`
	Refused string `json:"refused"`
}

// publishedOut are the outputs of published.
type publishedOut struct {
	// Record is what the issue keeps from here on, in place of Before.
	Record core.Record    `json:"record"`
	Before jsontext.Value `json:"before"`
	// End is how the stage ends, as finish gives it.
	End finished `json:"end"`
}

// corePublished takes in what was published: the record of the issue holds
// it, and what was refused stops the issue.
func corePublished(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var in struct {
		end     finished
		pushed  map[string]gitPushed
		pulls   map[string]pulled
		reviews map[string]struct {
			Refused string `json:"refused"`
		}
	}
	if err := c.inputs(map[string]any{"end": &in.end, "pushed": &in.pushed, "pulls": &in.pulls, "reviews": &in.reviews}); err != nil {
		return err
	}
	now := time.Now().UTC()
	rec := t.rec
	var refused []string
	for _, name := range slices.Sorted(maps.Keys(in.pushed)) {
		p, pub := in.pushed[name], rec.Repos[name]
		if p.Refused != "" {
			refused = append(refused, p.Refused)
			continue
		}
		if p.Head != pub.Head {
			pub.Head, pub.Pushed = p.Head, now
		}
		if p.Others > 0 {
			c.logf("%s took in %d commits of others", name, p.Others)
		}
		rec = rec.With(name, pub)
	}
	for _, name := range slices.Sorted(maps.Keys(in.pulls)) {
		p, pub := in.pulls[name], rec.Repos[name]
		if p.Refused != "" {
			refused = append(refused, p.Refused)
			continue
		}
		pub.Pull, pub.URL, pub.Public = p.Number, p.URL, p.Public
		rec = rec.With(name, pub)
	}
	for _, name := range slices.Sorted(maps.Keys(in.reviews)) {
		if why := in.reviews[name].Refused; why != "" {
			refused = append(refused, why)
			continue
		}
		pub := rec.Repos[name]
		pub.Reviewed = in.end.Work.Reviews[name].Commit
		rec = rec.With(name, pub)
	}
	out := publishedOut{Record: rec, Before: c.raw("record"), End: in.end}
	out.End.Publish = false
	if out.End.Before, err = json.Marshal(rec, json.Deterministic(true)); err != nil {
		return err
	}
	if out.End.Record != nil {
		last := *out.End.Record
		last.Slug, last.Repos = rec.Slug, rec.Repos
		out.End.Record = &last
	}
	if out.End.Facts == nil {
		out.End.Facts = map[string]string{}
	}
	out.End.Facts["pulls"] = strings.Join(rec.Pulls(), ", ")
	if len(refused) > 0 {
		c.logf("%s stops: %s", t.issue, strings.Join(refused, "; "))
		out.End.End, out.End.Keep = endStop, false
		out.End.Stopped = &core.Stopped{V: core.MemoryVersion, Issue: t.issue, Stage: t.stage.Name, Reason: strings.Join(refused, "; "),
			Run: t.run, Tokens: out.End.Facts["tokens"], At: now}
	}
	return c.WriteOutputs(out)
}

// forgeDocs adds to the documents of a role what comes of the forge, and of
// what is published: findings, the change, checks, threads, conflicts, and
// the templates of the repositories.
func (c *Call) forgeDocs(ctx context.Context, t stageTask, role *config.Role, docs *workspace.Documents) error {
	pulls, err := c.pullDocs(ctx, t, role)
	if err != nil {
		return err
	}
	docs.More, docs.Threads, docs.Pulls = map[string][]byte{}, map[string]string{}, pulls.Names()
	for _, pub := range t.rec.Repos {
		docs.Named = docs.Named || pub.Head != ""
	}
	_, reviews := role.Can["review"]
	for _, name := range docs.Pulls {
		// What is reviewed is what is in the worktree.
		st, err := git.Git{Dir: t.dirs.RepoDir(t.issue, name)}.State(ctx)
		if err != nil {
			return err
		}
		if p := pulls.Pulls[name].Pull; reviews && (st.Head != p.Head || st.Status != "") {
			return fmt.Errorf("the worktree of %s is not %s as it is at %s, at %.12s", name, t.rec.Repos[name].Branch, p.URL, p.Head)
		}
	}
	for _, get := range role.Gets {
		if len(docs.Pulls) == 0 && get != "conflict" {
			continue
		}
		threads := map[string]string{}
		switch get {
		case "findings":
			docs.More["findings.md"], threads, docs.Ignored = pulls.Findings(docs.Issue)
		case "threads":
			docs.More["threads.md"], threads = pulls.Threads(t.issue)
		case "checks":
			docs.More["checks.md"] = pulls.Checks(t.issue)
		case "diff":
			diff, err := pulls.Diff(ctx, t.dirs, t.issue)
			if err != nil {
				return err
			}
			maps.Copy(docs.More, diff)
		case "conflict":
			doc, err := workspace.Conflict(ctx, t.cfg, t.dirs, t.issue)
			if err != nil {
				return err
			}
			if doc != nil {
				docs.More["conflict.md"] = doc
			}
		}
		maps.Copy(docs.Threads, threads)
	}
	if role.Code != "write" || t.stage.Kind == "merge" {
		return nil
	}
	docs.Templates = map[string]workspace.RepoTemplates{}
	for _, name := range slices.Sorted(maps.Keys(t.cfg.Repos)) {
		tm, err := c.templates(ctx, t, name, docs.Issue.Type)
		if err != nil {
			return err
		}
		if t.rec.Repos[name].Pull > 0 {
			tm.Pull = ""
		}
		docs.Templates[name] = tm
	}
	return nil
}

// templates are those of a repository, for an issue of the type.
func (c *Call) templates(ctx context.Context, t stageTask, name, typ string) (workspace.RepoTemplates, error) {
	var branches, owners map[string]string
	if err := c.inputs(map[string]any{"branches": &branches, "templates": &owners}); err != nil {
		return workspace.RepoTemplates{}, err
	}
	branch := cmp.Or(branches[name], t.cfg.Repos[name].Base)
	if branch == "" {
		return workspace.RepoTemplates{}, nil
	}
	tm, _, err := t.dirs.Templates(ctx, t.cfg, name, branch, owners[name], typ, core.Prefix(t.cfg, typ))
	return tm, err
}

// pullDocs reads what the forge knows of an issue, for the documents of a
// role that gets some of it.
func (c *Call) pullDocs(ctx context.Context, t stageTask, role *config.Role) (workspace.PullDocs, error) {
	docs := workspace.PullDocs{Pulls: map[string]workspace.PullDoc{}}
	needs := slices.ContainsFunc(role.Gets, func(g string) bool { return slices.Contains([]string{"findings", "diff", "checks", "threads"}, g) })
	if _, reviews := role.Can["review"]; !needs && !reviews {
		return docs, nil
	}
	published := false
	for _, pub := range t.rec.Repos {
		published = published || pub.Pull > 0
	}
	if !published {
		return docs, nil
	}
	accounts, err := c.accounts()
	if err != nil {
		return docs, err
	}
	for _, name := range slices.Sorted(maps.Keys(accounts)) {
		// An account of the tracker has nothing to do with one of the forge.
		if id := t.cfg.Identities[name]; id != nil && id.Forge() && accounts[name].Login != "" {
			docs.Logins = append(docs.Logins, accounts[name].Login)
		}
	}
	docs.Author = accounts[t.author()].Login
	docs.Reviewer = accounts[cmp.Or(t.claim.Identities.Reviewer, t.rec.Reviewer)].Login
	f, err := c.forge(ctx, t.cfg, t.reader())
	if err != nil {
		return docs, err
	}
	pulls, err := t.pulls(ctx, f)
	if err != nil {
		return docs, err
	}
	who, err := c.committer(t.cfg, t.author())
	if err != nil {
		return docs, err
	}
	for _, p := range pulls {
		d := workspace.PullDoc{Pull: p.Pull, Published: p.pub}
		if d.Talk, err = f.Talk(ctx, p.repo, p.Number); err != nil {
			return docs, err
		}
		if d.Others, err = t.dirs.Others(ctx, t.issue, p.name, p.Base, who.Email); err != nil {
			return docs, err
		}
		docs.Pulls[p.name] = d
	}
	return docs, nil
}
