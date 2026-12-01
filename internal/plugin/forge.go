package plugin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/forge"
	"github.com/opstruss/flow/internal/forge/github"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/publish"
	"github.com/opstruss/flow/internal/template"
	"github.com/opstruss/flow/internal/workspace"
)

// The tasks of the plugin forge, which read and write pull requests.
func init() {
	tasks["forge"] = map[string]task{
		"checks": forgeChecks,
		"pull":   forgePull,
		"review": forgeReview,
		"reply":  forgeReply,
		"merge":  forgeMerge,
	}
}

// githubURL is the API of GitHub, and remoteURL is where a repository is
// fetched from and pushed to, or fakes of them in tests.
var (
	githubURL = github.API
	remoteURL = workspace.HTTPS
)

// pollFirst and pollMost are how long is between two looks at what the forge
// does: the first time, and at last. checksLate is how long after a push its
// checks may take to be there.
var (
	pollFirst  = 2 * time.Second
	pollMost   = 30 * time.Second
	checksLate = 90 * time.Second
)

// account is what a unit identity gives.
type account struct {
	Login string `json:"login"`
	Email string `json:"email"`
}

// accounts are the outputs of the unit identity, by the names of the
// identities.
func (c *Call) accounts() (map[string]account, error) {
	var all map[string]account
	err := c.input("identities", &all)
	return all, err
}

// token is the token for GitHub of an identity.
func (c *Call) token(ctx context.Context, cfg *config.Config, identity string) (string, error) {
	t, err := c.tokenOf(ctx, cfg, identity)
	return t.Text, err
}

// tokenOf is the token for GitHub of an identity, with what it may do.
func (c *Call) tokenOf(ctx context.Context, cfg *config.Config, identity string) (github.Token, error) {
	id := cfg.Identities[identity]
	if id == nil {
		return github.Token{}, fmt.Errorf("no identity %q", identity)
	}
	credentials, err := c.credentials()
	if err != nil {
		return github.Token{}, err
	}
	secret := credentials[id.Secret]
	if secret == "" {
		return github.Token{}, fmt.Errorf("no secret %s in credentials of the unit flow in opstruss.yaml, which holds the credential of the identity %s", id.Secret, identity)
	}
	switch id.Kind {
	case "github":
		return github.Token{Text: secret}, nil
	case "github-app":
		token, err := github.App{URL: githubURL, ID: id.AppID, Key: secret}.Token(ctx, id.InstallationID)
		if err != nil {
			return github.Token{}, fmt.Errorf("the identity %s: %w", identity, err)
		}
		return token, nil
	}
	return github.Token{}, fmt.Errorf("the identity %s is of kind %s, which is none of the forge", identity, id.Kind)
}

// forge is the forge, as an identity.
func (c *Call) forge(ctx context.Context, cfg *config.Config, identity string) (forge.Forge, error) {
	token, err := c.token(ctx, cfg, identity)
	if err != nil {
		return nil, err
	}
	return &github.Client{URL: githubURL, Token: token}, nil
}

// committer is who makes the commits of an identity: what the file says, or
// the account.
func (c *Call) committer(cfg *config.Config, identity string) (git.User, error) {
	id := cfg.Identities[identity]
	if id == nil {
		return git.User{}, fmt.Errorf("no identity %q", identity)
	}
	if id.Git != nil {
		return git.User{Name: id.Git.Name, Email: id.Git.Email}, nil
	}
	all, err := c.accounts()
	if err != nil {
		return git.User{}, err
	}
	a := all[identity]
	if a.Login == "" || a.Email == "" {
		return git.User{}, fmt.Errorf("identities.%s has no git, and opstruss up has not read its account; run opstruss up -d", identity)
	}
	return git.User{Name: a.Login, Email: a.Email}, nil
}

// forgeRepo is a repository on the forge.
func forgeRepo(cfg *config.Config, name string) (forge.Repo, error) {
	repo := cfg.Repos[name]
	if repo == nil {
		return forge.Repo{}, fmt.Errorf("no repository %q", name)
	}
	owner, n, err := config.ParseRepoURL(repo.URL)
	return forge.Repo{Owner: owner, Name: n}, err
}

// clone is the clone of a repository, for an identity, or for none that
// reaches its remote with "".
func (c *Call) clone(ctx context.Context, cfg *config.Config, dirs workspace.Dirs, name, base, identity string) (workspace.Clone, error) {
	repo := cfg.Repos[name]
	if repo == nil {
		return workspace.Clone{}, fmt.Errorf("no repository %q", name)
	}
	k := workspace.Clone{Dirs: dirs, Config: cfg, Name: name, Base: cmp.Or(repo.Base, base), URL: remoteURL(repo.URL)}
	if k.Base == "" {
		return k, fmt.Errorf("repos.%s has no base, and opstruss up has not read its default branch", name)
	}
	if identity == "" {
		return k, nil
	}
	var err error
	k.Token, err = c.token(ctx, cfg, identity)
	return k, err
}

// author is the identity that writes the code of the issue of a stage, for
// what reads the forge as well.
func (t stageTask) author() string {
	return cmp.Or(t.claim.Identities.Author, t.rec.Author, t.cfg.IdentityFor("author", ""))
}

// reader is the identity that a stage reads the forge as.
func (t stageTask) reader() string { return cmp.Or(t.claim.Identities.Reviewer, t.author()) }

// pullOf is a pull request of an issue.
type pullOf struct {
	name string
	repo forge.Repo
	pub  core.Published
	*forge.Pull
	// unpublished is true when the worktree holds commits of its branch that
	// are not published.
	unpublished bool
}

// known reports whether the head of a pull request is one that the flow
// pushed, or that was reviewed, as with commits of others.
func (p pullOf) known() bool { return p.Head == p.pub.Head || p.Head == p.pub.Reviewed }

// pulls reads the pull requests of the issue of a stage, without those that
// are merged. One that a person closed is an error.
func (t stageTask) pulls(ctx context.Context, f forge.Forge) ([]pullOf, error) {
	var out []pullOf
	for _, name := range slices.Sorted(maps.Keys(t.rec.Repos)) {
		pub := t.rec.Repos[name]
		if pub.Pull == 0 || pub.Merged {
			continue
		}
		p, err := t.pull(ctx, f, name, pub)
		switch {
		case err != nil:
			return nil, err
		case p.State == forge.Closed:
			return nil, fmt.Errorf("the pull request %s was closed", p.URL)
		case p.State != forge.Merged:
			out = append(out, p)
		}
	}
	return out, nil
}

func (t stageTask) pull(ctx context.Context, f forge.Forge, name string, pub core.Published) (pullOf, error) {
	repo, err := forgeRepo(t.cfg, name)
	if err != nil {
		return pullOf{}, err
	}
	p, err := f.Pull(ctx, repo, pub.Pull)
	return pullOf{name: name, repo: repo, pub: pub, Pull: p}, err
}

// poll looks at something until it is done, for as long as a step may take.
func poll(ctx context.Context, most time.Duration, look func() (done bool, waits string, err error)) error {
	ctx, stop := context.WithTimeout(ctx, most)
	defer stop()
	wait := pollFirst
	for {
		done, waits, err := look()
		if err != nil || done {
			return err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("%s after %s, which is limits.step_timeout", waits, most)
			}
			return ctx.Err()
		case <-t.C:
		}
		wait = min(wait*3/2, pollMost)
	}
}

// running reports whether the checks of a pull request are not over yet.
// Those of a commit that was pushed a moment ago may not be there.
func (p pullOf) running(now time.Time) bool {
	switch p.Checks.State {
	case forge.Running:
		return true
	case forge.None:
		return p.Mergeable != forge.Dirty && now.Sub(p.pub.Pushed) < checksLate
	}
	return false
}

// redChecks says which checks of a pull request did not pass.
func redChecks(p pullOf) string {
	var names []string
	for _, k := range p.Checks.Failed() {
		names = append(names, k.Name)
	}
	if len(names) == 0 {
		return p.name
	}
	return p.name + " (" + strings.Join(names, ", ") + ")"
}

// forgeChecks waits for the checks of the pull requests of an issue, and
// gives why the stage rejects them without an agent: one that did not pass.
func forgeChecks(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	f, err := c.forge(ctx, t.cfg, t.reader())
	if err != nil {
		return err
	}
	var pulls []pullOf
	told := ""
	err = poll(ctx, time.Duration(t.cfg.Limits.StepTimeout), func() (bool, string, error) {
		var err error
		if pulls, err = t.pulls(ctx, f); err != nil {
			return false, "", err
		}
		var running []string
		for _, p := range pulls {
			if p.running(time.Now()) {
				running = append(running, p.URL)
			}
		}
		waits := "the checks of " + strings.Join(running, ", ") + " are not over"
		if len(running) > 0 && waits != told {
			c.logf("%s", waits)
			told = waits
		}
		return len(running) == 0, waits, nil
	})
	if err != nil {
		return err
	}
	var red []string
	for _, p := range pulls {
		c.logf("%s: checks %s", p.URL, p.Checks.State)
		if p.Checks.State == forge.Failed {
			red = append(red, redChecks(p))
		}
	}
	out := map[string]string{"rejected": ""}
	if len(red) > 0 {
		out["rejected"] = "Checks of the pull request did not pass: " + strings.Join(red, "; ") + "."
	}
	return c.WriteOutputs(out)
}

// pulled are the outputs of pull.
type pulled struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Public bool   `json:"public"`
	// Refused is why there is none, for a person to see to, or "".
	Refused string `json:"refused"`
}

// forgePull opens the pull request of the branch of an issue, unless it is
// open already.
func forgePull(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var name string
	var p core.Publication
	if err := c.inputs(map[string]any{"repo": &name, "publication": &p}); err != nil {
		return err
	}
	repo, err := forgeRepo(t.cfg, name)
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	f, err := c.forge(ctx, t.cfg, t.author())
	if err != nil {
		return err
	}
	pull, err := f.Find(ctx, repo, p.Branch)
	if err != nil {
		return err
	}
	switch {
	case pull != nil && pull.State == forge.Closed:
		return c.WriteOutputs(pulled{Refused: "the pull request " + pull.URL + " was closed"})
	case pull != nil && pull.State == forge.Merged && p.Tree != "":
		return c.WriteOutputs(pulled{Refused: "the pull request " + pull.URL + " is merged already, and what came after it is on " + p.Branch + " of " + name})
	case pull == nil:
		pull, err = f.Open(ctx, repo, forge.NewPull{Head: p.Branch, Base: p.Base, Title: p.Title, Body: p.Body})
		if errors.Is(err, forge.ErrRefused) {
			return c.WriteOutputs(pulled{Refused: "GitHub refused the pull request of " + p.Branch + " of " + name + ": " + err.Error()})
		}
		if err != nil {
			return err
		}
		c.logf("opened %s", pull.URL)
	}
	return c.WriteOutputs(pulled{Number: pull.Number, URL: pull.URL, Public: pull.Public})
}

// reviewing is a review to make of a pull request.
type reviewing struct {
	Pull     int          `json:"pull"`
	Commit   string       `json:"commit"`
	Approve  bool         `json:"approve"`
	Body     string       `json:"body"`
	Comments []lineRemark `json:"comments"`
	Resolve  []string     `json:"resolve"`
}

// lineRemark is a comment of it on a line.
type lineRemark struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Left bool   `json:"left"`
	Body string `json:"body"`
}

// forgeReview makes a review of a pull request, unless it is there, and
// closes the threads that are answered.
func forgeReview(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var name string
	var r reviewing
	if err := c.inputs(map[string]any{"repo": &name, "review": &r}); err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	f, err := c.forge(ctx, t.cfg, t.claim.Identities.Reviewer)
	if err != nil {
		return err
	}
	p, err := t.pull(ctx, f, name, core.Published{Pull: r.Pull})
	if err != nil {
		return err
	}
	talk, err := f.Talk(ctx, p.repo, r.Pull)
	if err != nil {
		return err
	}
	me, err := f.Viewer(ctx)
	if err != nil {
		return err
	}
	out := map[string]string{"refused": ""}
	// A run that was cut off may have made it.
	verdict := map[bool]string{true: "approved", false: "changes_requested"}[r.Approve]
	there := slices.ContainsFunc(talk.Reviews, func(v forge.Review) bool {
		return forge.SameLogin(v.Author, me.Login) && v.Commit == r.Commit && v.Verdict == verdict && strings.TrimSpace(v.Body) == strings.TrimSpace(r.Body)
	})
	if !there {
		in := forge.NewReview{Commit: r.Commit, Approve: r.Approve, Body: r.Body}
		for _, l := range r.Comments {
			in.Comments = append(in.Comments, forge.LineComment(l))
		}
		err := f.Review(ctx, p.Pull, in)
		if errors.Is(err, forge.ErrRefused) && len(in.Comments) > 0 {
			// The diff of GitHub is another one, as of a file that moved.
			c.logf("%v; the comments go in the body", err)
			for _, l := range r.Comments {
				in.Body = strings.TrimSpace(in.Body + "\n\n" + remarkText(l.Path, l.Line, l.Body))
			}
			in.Comments = nil
			err = f.Review(ctx, p.Pull, in)
		}
		if errors.Is(err, forge.ErrRefused) {
			out["refused"] = "GitHub refused the review of " + p.URL + ": " + err.Error()
			return c.WriteOutputs(out)
		}
		if err != nil {
			return err
		}
		c.logf("%s %s", strings.ReplaceAll(verdict, "_", " "), p.URL)
	}
	for _, id := range r.Resolve {
		i := slices.IndexFunc(talk.Threads, func(th forge.Thread) bool { return th.ID == id })
		if i < 0 || talk.Threads[i].Resolved {
			continue
		}
		if err := f.Resolve(ctx, id); errors.Is(err, forge.ErrRefused) {
			// The review is there, and says what it has to.
			c.logf("the thread %s stays open: %v", id, err)
		} else if err != nil {
			return err
		}
	}
	return c.WriteOutputs(out)
}

// remarkText writes a remark of a review that is on no line of the change.
func remarkText(path string, line int, body string) string {
	where := ""
	switch {
	case path != "" && line > 0:
		where = fmt.Sprintf("`%s`, line %d: ", path, line)
	case path != "":
		where = "`" + path + "`: "
	}
	return "- " + strings.ReplaceAll(where+strings.TrimSpace(body), "\n", "\n  ")
}

// replying is an answer in a thread of a review.
type replying struct {
	Repo   string `json:"repo"`
	Thread string `json:"thread"`
	Body   string `json:"body"`
}

// forgeReply answers threads of reviews, once each.
func forgeReply(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	var replies []replying
	if err := c.input("replies", &replies); err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	f, err := c.forge(ctx, t.cfg, t.author())
	if err != nil {
		return err
	}
	me, err := f.Viewer(ctx)
	if err != nil {
		return err
	}
	talks := map[string]*forge.Talk{}
	for _, r := range replies {
		if talks[r.Repo] == nil {
			repo, err := forgeRepo(t.cfg, r.Repo)
			if err != nil {
				return err
			}
			if talks[r.Repo], err = f.Talk(ctx, repo, t.rec.Repos[r.Repo].Pull); err != nil {
				return err
			}
		}
		i := slices.IndexFunc(talks[r.Repo].Threads, func(th forge.Thread) bool { return th.ID == r.Thread })
		if i < 0 || slices.ContainsFunc(talks[r.Repo].Threads[i].Comments, func(cm forge.Comment) bool {
			return forge.SameLogin(cm.Author, me.Login) && strings.TrimSpace(cm.Body) == strings.TrimSpace(r.Body)
		}) {
			continue
		}
		if err := f.Reply(ctx, r.Thread, r.Body); errors.Is(err, forge.ErrRefused) {
			c.logf("no answer in the thread %s: %v", r.Thread, err)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// merging are the outputs of merge.
type merging struct {
	// Record is what the issue keeps from here on, in place of Before.
	Record *core.Record `json:"record"`
	// Conflict is true when an agent has to resolve a conflict.
	Conflict bool `json:"conflict"`
	// Cut is why the stage goes on in another run, by itself, or "".
	Cut string `json:"cut"`
	// Facts are for the status of an issue that waits, or null.
	Facts map[string]string `json:"facts"`
}

// forgeMerge merges the pull requests of an issue, each after those of the
// repositories that it comes after. It stops at the first that cannot be
// merged now: one that lacks commits of its base gets them, and the stage
// goes on once its checks are over; one that conflicts is for an agent; one
// whose checks did not pass goes back; and one that a rule holds is for a
// person.
func forgeMerge(c *Call) error {
	t, err := c.stageTask()
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	unlock, err := t.dirs.Lock(ctx, t.issue, t.run, c.Log)
	if err != nil {
		return err
	}
	defer unlock()
	if err := t.markRan(); err != nil {
		return err
	}
	f, err := c.forge(ctx, t.cfg, t.claim.Identities.Merger)
	if err != nil {
		return err
	}
	out := merging{Record: &t.rec}
	decide := func(d *workspace.Decided) error {
		c.logf("%s", d.Summary)
		if err := t.role().Decide(d); err != nil {
			return err
		}
		return c.WriteOutputs(out)
	}
	var merged []string
	pulls := 0
	for _, name := range mergeOrder(t.cfg) {
		pub := t.rec.Repos[name]
		if pub.Pull == 0 {
			continue
		}
		if pulls++; pub.Merged {
			continue
		}
		k := workspace.Clone{Dirs: t.dirs, Config: t.cfg, Name: name}
		unpublished, err := k.Unpublished(ctx, t.issue, pub)
		if err != nil {
			return err
		}
		p, err := c.mergeable(ctx, t, f, name, pub)
		if err != nil {
			return err
		}
		p.unpublished = unpublished
		switch {
		case p.State == forge.Merged:
		case p.State == forge.Closed:
			return fmt.Errorf("the pull request %s was closed", p.URL)
		case p.Draft:
			return fmt.Errorf("the pull request %s is a draft", p.URL)
		case !p.known():
			// What an agent began to resolve is of the branch as it was.
			if err := k.GiveUp(ctx, t.issue); err != nil {
				return err
			}
			return decide(&workspace.Decided{Verdict: core.Pass, Again: true, Summary: p.URL + " has commits that were not reviewed."})
		case p.unpublished:
			if err := c.pushRest(ctx, t, p, &out); err != nil {
				return err
			}
			return decide(&workspace.Decided{Verdict: core.Pass, Again: true, Summary: p.URL + " has commits that were not reviewed."})
		case p.Mergeable == forge.Dirty:
			return c.takeBase(ctx, t, p, out, true)
		case p.Checks.State == forge.Failed:
			return decide(&workspace.Decided{Verdict: core.Fail, Summary: "Checks of the pull request did not pass: " + redChecks(p) + "."})
		case p.Mergeable == forge.Behind:
			return c.takeBase(ctx, t, p, out, false)
		case p.Mergeable == forge.Blocked && p.Decision == forge.ReviewRequired && pub.Reviewed != "" && pub.Reviewed != p.Head:
			return decide(&workspace.Decided{Verdict: core.Pass, Again: true, Summary: p.URL + " has to be reviewed again after it took in its base."})
		case p.Mergeable == forge.Blocked:
			return fmt.Errorf("GitHub holds %s: %s", p.URL, blockedBy(p))
		default:
			moved, err := c.merge(ctx, t, f, p)
			if err != nil {
				return err
			}
			if moved {
				return decide(&workspace.Decided{Verdict: core.Pass, Again: true, Summary: p.URL + " has commits that were not reviewed."})
			}
			c.logf("merged %s", p.URL)
		}
		pub.Merged = true
		rec := out.Record.With(name, pub)
		out.Record = &rec
		merged = append(merged, p.URL)
	}
	switch {
	case pulls == 0:
		return errors.New("the issue has no pull request to merge")
	case len(merged) == 0:
		return decide(&workspace.Decided{Verdict: core.Pass, Summary: "Its pull requests are merged."})
	}
	return decide(&workspace.Decided{Verdict: core.Pass, Summary: "Merged " + strings.Join(merged, ", ") + "."})
}

// mergeOrder are the repositories, each after those that it comes after.
func mergeOrder(cfg *config.Config) []string {
	var order []string
	var visit func(name string)
	visit = func(name string) {
		if slices.Contains(order, name) || cfg.Repos[name] == nil {
			return
		}
		for _, after := range cfg.Repos[name].After {
			visit(after)
		}
		order = append(order, name)
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Repos)) {
		visit(name)
	}
	return order
}

// mergeable waits until the forge knows whether a pull request can be
// merged, and its checks are over.
func (c *Call) mergeable(ctx context.Context, t stageTask, f forge.Forge, name string, pub core.Published) (p pullOf, err error) {
	told := ""
	err = poll(ctx, time.Duration(t.cfg.Limits.StepTimeout), func() (bool, string, error) {
		var err error
		if p, err = t.pull(ctx, f, name, pub); err != nil || p.State != forge.Open || !p.known() || p.Mergeable == forge.Dirty {
			return err == nil, "", err
		}
		waits := ""
		switch {
		case p.running(time.Now()):
			waits = "the checks of " + p.URL + " are not over"
		case p.Mergeable == forge.Unknown:
			waits = "GitHub does not know whether " + p.URL + " can be merged"
		case p.Mergeable == forge.Blocked && p.Checks.State != forge.Failed && time.Since(pub.Pushed) < checksLate:
			// A check that it needs may not be there yet.
			waits = "GitHub holds " + p.URL
		}
		if waits != "" && waits != told {
			c.logf("%s", waits)
			told = waits
		}
		return waits == "", waits, nil
	})
	return p, err
}

// blockedBy says which rule holds a pull request, as far as GitHub tells.
func blockedBy(p pullOf) string {
	var why []string
	switch p.Decision {
	case forge.ReviewRequired:
		why = append(why, "it needs an approval, as of a person or a code owner")
	case forge.WantsChanges:
		why = append(why, "a review asks for changes")
	}
	for _, k := range p.Checks.List {
		if k.Required && k.State != forge.Passed {
			why = append(why, "the check "+k.Name+" is needed")
		}
	}
	if len(why) == 0 {
		return "a rule of the repository does not let it be merged"
	}
	return strings.Join(why, ", and ")
}

// takeBase takes the newest commit of the base into the branch of a pull
// request. A conflict is for an agent, and after the rest, the checks of the
// branch run again.
func (c *Call) takeBase(ctx context.Context, t stageTask, p pullOf, out merging, dirty bool) error {
	var branches map[string]string
	if err := c.input("branches", &branches); err != nil {
		return err
	}
	k, err := c.clone(ctx, t.cfg, t.dirs, p.name, branches[p.name], t.author())
	if err != nil {
		return err
	}
	who, err := c.committer(t.cfg, t.author())
	if err != nil {
		return err
	}
	flat := t.cfg.Repos[p.name].MergeMethod() == "rebase"
	message := "Merge branch '" + k.Base + "' into " + p.pub.Branch
	if flat {
		if message, err = c.mergeMessage(ctx, t, p); err != nil {
			return err
		}
	}
	pushed, err := k.TakeBase(ctx, t.issue, p.pub.Branch, message, flat, who)
	switch {
	case err != nil:
		return err
	case pushed.Refused != "":
		return errors.New(pushed.Refused)
	case pushed.Head == "":
		c.logf("%s conflicts with %s", p.URL, k.Base)
		out.Conflict = true
		return c.WriteOutputs(out)
	}
	if dirty && pushed.Head == p.Head {
		return fmt.Errorf("GitHub says that %s conflicts with %s, and git finds no conflict", p.URL, k.Base)
	}
	c.logf("%s holds %s now", p.URL, k.Base)
	pub := p.pub
	pub.Head, pub.Pushed = pushed.Head, time.Now().UTC()
	rec := out.Record.With(p.name, pub)
	out.Record = &rec
	out.Cut = p.URL + " took in " + k.Base + ", and its checks run again"
	// finish leaves the claim to dispatch then.
	if err := writeEnding(t.dirs, t.issue, ending{Run: t.run, Reason: out.Cut, Kind: core.EndPaused}); err != nil {
		return err
	}
	out.Facts = map[string]string{"state": "merging; " + out.Cut, "stage": stageFact(t.claim), "run": t.run, "pulls": strings.Join(t.rec.Pulls(), ", ")}
	return c.WriteOutputs(out)
}

// mergeMessage is the message of the commit that a pull request becomes: its
// title, and its body. What people changed in them is checked again.
func (c *Call) mergeMessage(ctx context.Context, t stageTask, p pullOf) (string, error) {
	title, body := mergeText(p)
	check, err := c.checker(t)
	if err != nil {
		return "", err
	}
	typ, err := t.role().Type()
	if err != nil {
		return "", err
	}
	tm, err := c.templates(ctx, t, p.name, typ)
	if err != nil {
		return "", err
	}
	if found := check.Text(publish.Commit, "the title and body of "+p.URL, title+"\n\n"+body, publish.Lines(tm.Pull)); len(found) > 0 {
		return "", fmt.Errorf("what would be the commit may not be published: %s", foundText(found))
	}
	return strings.TrimSpace(title + "\n\n" + body), nil
}

// mergeText is the first line of the commit that a pull request becomes, and
// the rest.
func mergeText(p pullOf) (title, body string) {
	return fmt.Sprintf("%s (#%d)", p.Title, p.Number), publish.WithoutComments(p.Body)
}

// mergeTries is how often a merge is asked for that GitHub wants tried again.
const mergeTries = 4

// merge merges a pull request, or gives true for one whose head moved.
func (c *Call) merge(ctx context.Context, t stageTask, f forge.Forge, p pullOf) (moved bool, err error) {
	if err := c.mergeOthers(ctx, t, p); err != nil {
		return false, err
	}
	in := forge.Merge{Method: t.cfg.Repos[p.name].MergeMethod(), Head: p.Head}
	if in.Method != "rebase" {
		if _, err := c.mergeMessage(ctx, t, p); err != nil {
			return false, err
		}
		in.Title, in.Body = mergeText(p)
	}
	for try := 1; ; try++ {
		failed := f.Merge(ctx, p.Pull, in)
		if failed == nil {
			return false, nil
		}
		// Its answer may be lost, its head may have moved, and so may its
		// base, which GitHub wants tried again.
		now, err := t.pull(ctx, f, p.name, p.pub)
		switch {
		case err != nil:
			return false, errors.Join(failed, err)
		case now.State == forge.Merged:
			return false, nil
		case now.Head != in.Head:
			return true, nil
		case try == mergeTries || !strings.Contains(failed.Error(), "try the merge again"):
			return false, failed
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(pollFirst):
		}
	}
}

// mergeOthers says what commits of others on the branch of a pull request may
// not go to its base.
func (c *Call) mergeOthers(ctx context.Context, t stageTask, p pullOf) error {
	k := workspace.Clone{Dirs: t.dirs, Config: t.cfg, Name: p.name, Base: p.Base}
	who, err := c.committer(t.cfg, t.author())
	if err != nil {
		return err
	}
	commits, err := k.OfOthers(ctx, t.issue, "", p.Head, who.Email)
	if err != nil {
		return err
	}
	why, err := c.checkOthers(ctx, t, p.name)(git.Git{Dir: t.dirs.RepoDir(t.issue, p.name)}, commits)
	if err == nil && why != "" {
		err = errors.New(why)
	}
	return err
}

// pushRest pushes the commits of a branch that a run was cut off before it
// published.
func (c *Call) pushRest(ctx context.Context, t stageTask, p pullOf, out *merging) error {
	var branches map[string]string
	if err := c.input("branches", &branches); err != nil {
		return err
	}
	k, err := c.clone(ctx, t.cfg, t.dirs, p.name, branches[p.name], t.author())
	if err != nil {
		return err
	}
	who, err := c.committer(t.cfg, t.author())
	if err != nil {
		return err
	}
	pushed, err := k.Publish(ctx, t.issue, core.Publication{Branch: p.pub.Branch, Base: k.Base, Last: p.pub.Head, Flat: t.cfg.Repos[p.name].MergeMethod() == "rebase"}, who, c.checkOthers(ctx, t, p.name))
	if err != nil {
		return err
	}
	if pushed.Refused != "" {
		return errors.New(pushed.Refused)
	}
	pub := p.pub
	pub.Head, pub.Pushed = pushed.Head, time.Now().UTC()
	rec := out.Record.With(p.name, pub)
	out.Record = &rec
	return nil
}

// checkCommit runs check_commit of a repository on the message of a commit,
// and gives what it says when it refuses it.
func (c *Call) checkCommit(ctx context.Context, t stageTask, name, message string) (string, error) {
	argv := t.cfg.Repos[name].CheckCommit
	if len(argv) == 0 {
		return "", nil
	}
	slot, err := t.dirs.Slot(t.issue)
	if err != nil {
		return "", err
	}
	out, err := c.output(ctx, t.dirs.RepoDir(t.issue, name), slot, message, argv)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Sprintf("%s: %s", strings.Join(argv, " "), cmp.Or(strings.TrimSpace(out), err.Error())), nil
	}
	return "", err
}

// reviewBody fills the body of a review.
func reviewBody(root, body string, findings []string) (string, error) {
	text, err := template.Message(root, "review", map[string]string{"body": strings.TrimSpace(body), "findings": strings.Join(findings, "\n")})
	return strings.TrimSpace(text), err
}
