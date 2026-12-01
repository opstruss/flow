package workspace

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/forge"
	"github.com/opstruss/flow/internal/git"
)

// PullDocs are what the forge knows of an issue, for the documents of a
// role.
type PullDocs struct {
	// Pulls are the pull requests that are open, by the repository.
	Pulls map[string]PullDoc
	// Logins are the accounts of the identities of the file, Author the one
	// that writes the code of the issue, and Reviewer the one that reviews
	// it.
	Logins           []string
	Author, Reviewer string
}

// PullDoc is a pull request with what is said on it.
type PullDoc struct {
	Pull *forge.Pull
	Talk *forge.Talk
	core.Published
	// Others are the commits of others on its branch.
	Others []string
}

// skew is how far the clocks of two machines may be apart.
const skew = time.Minute

// since reports whether something came after what was pushed last.
func (p PullDoc) since(at time.Time) bool { return at.After(p.Pushed.Add(-skew)) }

// trusted reports whether what someone says counts: in a repository that is
// public, anyone can say something on a pull request.
func (d PullDocs) trusted(c forge.Comment) bool {
	return c.Member || slices.ContainsFunc(d.Logins, func(l string) bool { return forge.SameLogin(l, c.Author) })
}

// Names are the repositories with a pull request that is open.
func (d PullDocs) Names() []string { return slices.Sorted(maps.Keys(d.Pulls)) }

func at(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// heading writes the heading of a pull request.
func (p PullDoc) heading(b *strings.Builder, name string) {
	fmt.Fprintf(b, "\n## %s: %s\n\nBranch `%s`, at `%.12s`, into `%s`.\n", name, p.Pull.URL, p.Branch, p.Pull.Head, p.Pull.Base)
	if len(p.Others) > 0 {
		fmt.Fprintf(b, "\nOthers committed to it as well:\n\n```text\n%s\n```\n", strings.Join(p.Others, "\n"))
	}
}

// Others are the commits on the branch of an issue that are of others than
// the one with the email address, one line each.
func (d Dirs) Others(ctx context.Context, issue, name, base, email string) ([]string, error) {
	w := git.Git{Dir: d.RepoDir(issue, name)}
	out, err := w.Run(ctx, "log", "--no-merges", "--format=%ce%x00%h %an: %s", remoteRef(base)+"..HEAD")
	if err != nil {
		return nil, err
	}
	var others []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if by, text, ok := strings.Cut(l, "\x00"); ok && by != email {
			others = append(others, text)
		}
	}
	return others, nil
}

// said writes what someone says.
func said(b *strings.Builder, c forge.Comment, what string) {
	fmt.Fprintf(b, "\n%s, %s%s:\n\n%s\n", cmp.Or(c.Author, "someone"), at(c.At), what, quoted(c.Body))
}

// quoted writes a text as a quote.
func quoted(text string) string {
	return "> " + strings.ReplaceAll(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n", "\n> ")
}

// Findings is findings.md: what was found in the change since it was
// published, and what the checks say. It gives the threads, by their ids,
// and how much people said whose word does not count.
func (d PullDocs) Findings(issue core.Full) (doc []byte, threads map[string]string, ignored int) {
	threads = map[string]string{}
	var b strings.Builder
	fmt.Fprintf(&b, "# Findings on the change of %s\n", issue.Key)
	var first time.Time
	for _, name := range d.Names() {
		p := d.Pulls[name]
		if first.IsZero() || p.Pushed.Before(first) {
			first = p.Pushed
		}
		p.heading(&b, name)
		if failed := p.Pull.Checks.Failed(); len(failed) > 0 {
			b.WriteString("\n### Checks that failed\n")
			for _, c := range failed {
				checkLine(&b, c)
			}
		}
		for _, t := range p.Talk.Threads {
			if t.Resolved {
				continue
			}
			if !d.trusted(t.By()) {
				ignored++
				continue
			}
			threads[t.ID] = name
			where := ""
			if t.Outdated {
				where = ", which is not in the change any more"
			}
			fmt.Fprintf(&b, "\n### Thread `%s`: `%s`, line %d%s\n", t.ID, t.Path, t.Line, where)
			for _, c := range t.Comments {
				if !d.trusted(c) {
					ignored++
					continue
				}
				said(&b, c, "")
			}
		}
		n := 0
		say := func(c forge.Comment, what string) {
			switch {
			case strings.TrimSpace(c.Body) == "" || forge.SameLogin(c.Author, d.Author):
				return
			case !d.trusted(c):
				ignored++
				return
			}
			if n++; n == 1 {
				b.WriteString("\n### Said on the pull request\n")
			}
			said(&b, c, what)
		}
		for _, r := range p.Talk.Reviews {
			if r.Commit == p.Pull.Head || p.since(r.At) {
				say(r.Comment, map[string]string{"changes_requested": ", who asks for changes", "approved": ", who approved"}[r.Verdict])
			}
		}
		for _, c := range p.Talk.Comments {
			if p.since(c.At) {
				say(c, "")
			}
		}
	}
	n := 0
	for _, c := range issue.Comments {
		if len(d.Pulls) == 0 || core.OwnComment(issue.Key, c.ID) || !c.At.After(first.Add(-skew)) {
			continue
		}
		if n++; n == 1 {
			b.WriteString("\n## Said on the issue\n")
		}
		said(&b, forge.Comment{Author: oneLine(c.Author), Body: c.Body, At: c.At}, "")
	}
	return []byte(b.String()), threads, ignored
}

// checkLine writes a check.
func checkLine(b *strings.Builder, c forge.Check) {
	fmt.Fprintf(b, "\n- `%s`: %s", oneLine(c.Name), c.State)
	if c.Required {
		b.WriteString(", which a merge needs")
	}
	if c.URL != "" {
		fmt.Fprintf(b, ", %s", c.URL)
	}
	b.WriteString("\n")
	if says := strings.TrimSpace(c.Says); says != "" && c.State != forge.Passed {
		fmt.Fprintf(b, "\n%s\n", quoted(cut(says, saysMost)))
	}
}

// saysMost bounds what a check says of itself, in characters.
const saysMost = 4000

func cut(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + " …"
	}
	return text
}

// Checks is checks.md: the checks of the pull requests.
func (d PullDocs) Checks(issue string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Checks of the change of %s\n", issue)
	for _, name := range d.Names() {
		p := d.Pulls[name]
		p.heading(&b, name)
		if len(p.Pull.Checks.List) == 0 {
			fmt.Fprintf(&b, "\nAll of them: %s.\n", p.Pull.Checks.State)
		}
		for _, c := range p.Pull.Checks.List {
			checkLine(&b, c)
		}
	}
	return []byte(b.String())
}

// Threads is threads.md: the threads that the reviewer of the issue began,
// and that are not resolved, with what was answered.
func (d PullDocs) Threads(issue string) (doc []byte, threads map[string]string) {
	threads = map[string]string{}
	var b strings.Builder
	fmt.Fprintf(&b, "# Your threads on the change of %s\n", issue)
	for _, name := range d.Names() {
		p := d.Pulls[name]
		p.heading(&b, name)
		n := 0
		for _, t := range p.Talk.Threads {
			if t.Resolved || !forge.SameLogin(t.By().Author, d.Reviewer) {
				continue
			}
			n++
			threads[t.ID] = name
			fmt.Fprintf(&b, "\n### Thread `%s`: `%s`, line %d\n", t.ID, t.Path, t.Line)
			for _, c := range t.Comments {
				if d.trusted(c) {
					said(&b, c, "")
				}
			}
		}
		if n == 0 {
			b.WriteString("\nNone that is not resolved.\n")
		}
	}
	return []byte(b.String()), threads
}

// patchMost bounds the patch of a repository in a document, in bytes.
const patchMost = 1 << 20

// Diff is diff.md: the change of each repository, with its patches in files
// of their own, and what is new in it since it was reviewed last.
func (d PullDocs) Diff(ctx context.Context, dirs Dirs, issue string) (map[string][]byte, error) {
	docs := map[string][]byte{}
	var b strings.Builder
	fmt.Fprintf(&b, "# The change of %s\n", issue)
	for _, name := range d.Names() {
		p := d.Pulls[name]
		p.heading(&b, name)
		w := git.Git{Dir: dirs.RepoDir(issue, name)}
		head, err := w.Commit(ctx, "HEAD")
		if err != nil {
			return nil, err
		}
		from, err := w.MergeBase(ctx, head, remoteRef(p.Pull.Base))
		if err != nil {
			return nil, err
		}
		if err := patch(ctx, &b, docs, w, name+".patch", from, head); err != nil {
			return nil, err
		}
		if p.Reviewed == "" || p.Reviewed == head {
			continue
		}
		in, err := w.IsAncestor(ctx, p.Reviewed, head)
		if err != nil || !in {
			// A branch that was rebased holds it no more.
			continue
		}
		log, err := w.Run(ctx, "log", "--oneline", "--no-decorate", p.Reviewed+".."+head)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\n### Since you reviewed it last, at `%.12s`\n\n```text\n%s```\n", p.Reviewed, log)
		if err := patch(ctx, &b, docs, w, name+".since.patch", p.Reviewed, head); err != nil {
			return nil, err
		}
	}
	docs["diff.md"] = []byte(b.String())
	return docs, nil
}

// patch writes a patch, and what it holds.
func patch(ctx context.Context, b *strings.Builder, docs map[string][]byte, w git.Git, name, from, to string) error {
	stat, err := w.Run(ctx, "diff", "--no-ext-diff", "--no-color", "-M", "--stat=100", from, to)
	if err != nil {
		return err
	}
	text, err := w.Run(ctx, "diff", "--no-ext-diff", "--no-color", "-M", from, to)
	if err != nil {
		return err
	}
	cmd := fmt.Sprintf("git -C %s diff %.12s %.12s", w.Dir, from, to)
	if len(text) > patchMost {
		fmt.Fprintf(b, "\n`%s` shows it, which is too large for a document.\n", cmd)
	} else {
		docs[path.Join("diff", name)] = []byte(text)
		fmt.Fprintf(b, "\n`diff/%s` holds it, and `%s` shows it.\n", name, cmd)
	}
	fmt.Fprintf(b, "\n```text\n%s```\n", stat)
	return nil
}

// Conflict is conflict.md: the files of each worktree that conflict with the
// base, or nil when none does.
func Conflict(ctx context.Context, cfg *config.Config, dirs Dirs, issue string) ([]byte, error) {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(cfg.Repos)) {
		w := git.Git{Dir: dirs.RepoDir(issue, name)}
		with, err := w.Merging(ctx)
		if err != nil || with == "" {
			if err != nil {
				return nil, err
			}
			continue
		}
		files, err := w.Conflicts(ctx)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\n## %s\n\nIn `%s`, a merge of `%.12s` is not done. These files conflict, with marks (`<<<<<<<`, `=======`, `>>>>>>>`) where they do:\n\n",
			name, w.Dir, with)
		for _, f := range files {
			fmt.Fprintf(&b, "- `%s`\n", filepath.ToSlash(f))
		}
		log, err := w.Run(ctx, append([]string{"log", "--oneline", "--no-decorate", "--no-merges", "HEAD.." + with, "--"}, files...)...)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\nWhat the base changed in them meanwhile:\n\n```text\n%s```\n", log)
	}
	if b.Len() == 0 {
		return nil, nil
	}
	return []byte("# Conflicts of " + issue + " with what was merged meanwhile\n" + b.String()), nil
}

// Templates are the templates of a repository that agents fill: those of its
// default branch, which no branch of an issue changes. owners is the template
// of pull requests that the owner gives the repositories that have none, and
// kinds are the names that one of several may have. unclear are several of
// which none has such a name.
func (d Dirs) Templates(ctx context.Context, cfg *config.Config, name, branch, owners string, kinds ...string) (t RepoTemplates, unclear []string, err error) {
	g := git.Git{Dir: d.CloneDir(cfg, name)}
	ref := remoteRef(branch)
	file, unclear, err := pullTemplate(ctx, g, ref, cfg.Repos[name].PRTemplate, kinds)
	if err != nil {
		return t, nil, err
	}
	switch {
	case file != "":
		ok := false
		if t.Pull, ok, err = g.Show(ctx, ref, file); err != nil {
			return t, nil, err
		}
		if !ok {
			return t, nil, fmt.Errorf("%s of %s has no file %s, which repos.%s.pr_template names", branch, name, file, name)
		}
	case len(unclear) == 0:
		t.Pull = owners
	}
	text, ok, err := g.Show(ctx, ref, ".gitmessage")
	if err != nil || !ok {
		return t, unclear, err
	}
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	if text = strings.TrimSpace(strings.Join(lines, "\n")); text != "" {
		t.Commit = text + "\n"
	}
	return t, unclear, nil
}

// PullTemplateDoc and CommitTemplateDoc name the documents with the templates
// of a repository.
func PullTemplateDoc(repo string) string { return "pull-request-" + repo + ".md" }

// CommitTemplateDoc is the one of commits.
func CommitTemplateDoc(repo string) string { return "commit-" + repo + ".txt" }

// pullTemplate is the file of the template of pull requests of a repository,
// where GitHub looks for it, or "". Of several, it is the one that is named
// for a kind of issue; without one, it gives all of them.
func pullTemplate(ctx context.Context, g git.Git, ref, configured string, kinds []string) (file string, several []string, err error) {
	if configured != "" {
		return configured, nil, nil
	}
	for _, dir := range []string{".github", "", "docs"} {
		names, err := g.Names(ctx, ref, dir)
		if err != nil {
			return "", nil, err
		}
		for _, n := range names {
			if forge.IsPullTemplate(n) {
				return path.Join(dir, n), nil, nil
			}
		}
		for _, n := range names {
			if strings.ToLower(n) != "pull_request_template" {
				continue
			}
			here, err := g.Names(ctx, ref, path.Join(dir, n))
			if err != nil {
				return "", nil, err
			}
			for _, kind := range kinds {
				for _, s := range here {
					if base, _, _ := strings.Cut(strings.ToLower(s), "."); kind != "" && base == strings.ToLower(kind) {
						return path.Join(dir, n, s), nil, nil
					}
				}
			}
			for _, s := range here {
				several = append(several, path.Join(dir, n, s))
			}
		}
	}
	if len(several) == 1 {
		return several[0], nil, nil
	}
	return "", several, nil
}
