package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/git"
)

// remoteRef is the ref of a clone for a branch of its remote, as it was
// fetched last.
func remoteRef(branch string) string { return "refs/remotes/origin/" + branch }

// HTTPS is the address over HTTPS of a repository on GitHub, also of one that
// is written as SSH.
func HTTPS(url string) string {
	owner, name, err := config.ParseRepoURL(url)
	if err != nil {
		return url
	}
	return "https://github.com/" + owner + "/" + name + ".git"
}

// Clone is the clone of a repository, and the lock of what changes its refs.
type Clone struct {
	Dirs
	Config *config.Config
	// Name is the repository, and Base its branch that changes go to.
	Name, Base string
	// URL is where it is fetched from and pushed to, and Token is for that.
	URL, Token string
}

// git runs git in the clone, with its token.
func (c Clone) git() git.Git { return git.Git{Dir: c.CloneDir(c.Config, c.Name), Token: c.Token} }

// worktree runs git in the worktree of an issue.
func (c Clone) worktree(issue string) git.Git { return git.Git{Dir: c.RepoDir(issue, c.Name)} }

// Sync fetches the repository, and brings the worktree of an issue up to
// date: to the newest commit of the base while it holds no work, and to that
// of its branch once it has one. It gives false for one that holds work,
// which stays as it is.
func (c Clone) Sync(ctx context.Context, issue, branch string) (fresh bool, err error) {
	unlock, err := git.Lock(ctx, c.CloneLock(c.Name))
	if err != nil {
		return false, err
	}
	defer unlock()
	g := c.git()
	if err := g.Fetch(ctx, c.URL); err != nil {
		return false, err
	}
	path := c.RepoDir(issue, c.Name)
	if _, err := os.Stat(filepath.Join(path, ".git")); branch != "" && errors.Is(err, fs.ErrNotExist) {
		return c.again(ctx, issue, branch)
	}
	if fresh, err = g.Worktree(ctx, path, c.Base); fresh || err != nil || branch == "" {
		return fresh, err
	}
	w := c.worktree(issue)
	remote, err := w.Commit(ctx, remoteRef(branch))
	if err != nil || remote == "" {
		return false, err
	}
	on, err := w.Branch(ctx)
	if err != nil || on != branch {
		return false, err
	}
	st, err := w.State(ctx)
	if err != nil || st.Status != "" || st.Head == remote {
		return err == nil && st.Status == "", err
	}
	if ahead, err := w.IsAncestor(ctx, st.Head, remote); err != nil || !ahead {
		return false, err
	}
	ref := "refs/heads/" + branch
	if err := c.keepRef(c.Name, ref, st.Head, remote); err != nil {
		return false, err
	}
	if err := w.FastForward(ctx, remote); err != nil {
		return false, err
	}
	return true, c.keepRef(c.Name, ref, remote)
}

// again makes the worktree of an issue again, on its branch.
func (c Clone) again(ctx context.Context, issue, branch string) (fresh bool, err error) {
	g, path := c.git(), c.RepoDir(issue, c.Name)
	if _, err := g.Run(ctx, "worktree", "prune"); err != nil {
		return false, err
	}
	local, err := g.Commit(ctx, "refs/heads/"+branch)
	if err != nil {
		return false, err
	}
	remote, err := g.Commit(ctx, remoteRef(branch))
	switch {
	case err != nil:
		return false, err
	case local == "" && remote == "":
		return g.Worktree(ctx, path, c.Base)
	case local != "":
		_, err = g.Run(ctx, "worktree", "add", "--quiet", path, branch)
		return err == nil, err
	}
	if err := c.keepRef(c.Name, "refs/heads/"+branch, remote); err != nil {
		return false, err
	}
	_, err = g.Run(ctx, "worktree", "add", "--quiet", "--no-track", "-b", branch, path, remote)
	return err == nil, err
}

// Work is what is in the worktree of an issue and not published.
type Work struct {
	// Head is the commit that the worktree is at, and Parent the one that the
	// work is on top of: the last that was published, or that of the base
	// which the work began at.
	Head, Parent string
	// Tree are the files with the work, and Changed is true when they are not
	// those of Parent. Ahead is true when the base lacks commits of Head.
	Tree    string
	Changed bool
	Ahead   bool
	// With is the commit of the base that a merge takes in, or "".
	With string
	// Files are what the work changes, of Parent, or of With.
	Files []git.File
	// Nested are the repositories that it would add to the repository.
	Nested []string
}

// Work reads what an issue changed in its worktree since it was published.
func (c Clone) Work(ctx context.Context, issue string, pub core.Published) (Work, error) {
	w := c.worktree(issue)
	var k Work
	var err error
	if k.Head, err = w.Commit(ctx, "HEAD"); err != nil {
		return k, err
	}
	shared, remote := remoteRef(c.Base), ""
	if pub.Branch != "" {
		if remote, err = w.Commit(ctx, remoteRef(pub.Branch)); err != nil {
			return k, err
		}
	}
	if remote != "" {
		shared = remote
	}
	if pub.Head != "" && k.Head != remote {
		if on, err := w.IsAncestor(ctx, pub.Head, "HEAD"); err != nil {
			return k, err
		} else if !on {
			return k, fmt.Errorf("the worktree of %s is not on %.12s any more, which is published on %s", c.Name, pub.Head, pub.Branch)
		}
		if remote != "" {
			if on, err := w.IsAncestor(ctx, pub.Head, remote); err != nil {
				return k, err
			} else if !on {
				return k, fmt.Errorf("%s of %s was rewritten: it does not hold %.12s any more, which is published on it", pub.Branch, c.Name, pub.Head)
			}
		}
	}
	if k.Parent, err = w.MergeBase(ctx, k.Head, shared); err != nil {
		return k, err
	}
	if k.Parent == "" {
		return k, fmt.Errorf("the worktree of %s has nothing in common with %s", c.Name, c.Base)
	}
	if k.With, err = w.Merging(ctx); err != nil {
		return k, err
	}
	if k.Tree, err = w.Snapshot(ctx, k.Parent); err != nil {
		return k, err
	}
	before, err := w.Tree(ctx, k.Parent)
	if err != nil {
		return k, err
	}
	k.Changed = k.Tree != before || k.With != ""
	if in, err := w.IsAncestor(ctx, k.Head, remoteRef(c.Base)); err != nil {
		return k, err
	} else if !in {
		k.Ahead = true
	}
	from := k.Parent
	if k.With != "" {
		from = k.With
	}
	if k.Files, err = w.Diff(ctx, from, k.Tree, 0); err != nil {
		return k, err
	}
	k.Nested, err = w.Nested(ctx, from, k.Tree)
	return k, err
}

// Taken reports whether the name of a branch is taken in the repository, by
// another than the issue, which published none yet.
func (c Clone) Taken(ctx context.Context, issue, branch string) (bool, error) {
	w := c.worktree(issue)
	on, err := w.Branch(ctx)
	if err != nil {
		return false, err
	}
	remote, err := w.Commit(ctx, remoteRef(branch))
	if err != nil {
		return false, err
	}
	if on != branch {
		local, err := w.Commit(ctx, "refs/heads/"+branch)
		return remote != "" || local != "", err
	}
	if remote == "" {
		return false, nil
	}
	// Its own, when it was cut off after it pushed.
	own, err := w.IsAncestor(ctx, remote, "HEAD")
	return !own, err
}

// Pushed is what Publish did.
type Pushed struct {
	// Head is the commit that the branch is at, and Others how many commits
	// of others were taken in.
	Head   string
	Others int
	// Refused is why nothing was pushed, for a person to see to, or "".
	Refused string
}

// Publish commits the work of an issue, takes in what others pushed to its
// branch, and pushes it. check says what of the commits of others may not be
// published. It can run again after it was cut off.
func (c Clone) Publish(ctx context.Context, issue string, p core.Publication, who git.User, check func(w git.Git, commits []string) (string, error)) (Pushed, error) {
	unlock, err := git.Lock(ctx, c.CloneLock(c.Name))
	if err != nil {
		return Pushed{}, err
	}
	defer unlock()
	if err := c.git().Fetch(ctx, c.URL); err != nil {
		return Pushed{}, err
	}
	return c.publish(ctx, issue, p, who, check)
}

func (c Clone) publish(ctx context.Context, issue string, p core.Publication, who git.User, check func(w git.Git, commits []string) (string, error)) (Pushed, error) {
	w := c.worktree(issue)
	ref := "refs/heads/" + p.Branch
	local, err := w.Commit(ctx, ref)
	if err != nil {
		return Pushed{}, err
	}
	remote, err := w.Commit(ctx, remoteRef(p.Branch))
	if err != nil {
		return Pushed{}, err
	}
	if p.Flat {
		if why, err := c.flat(ctx, w, p, remote, who); err != nil || why != "" {
			return Pushed{Refused: why}, err
		}
	}
	if remote != "" && check != nil {
		commits, err := c.OfOthers(ctx, issue, p.Last, remote, who.Email)
		if err != nil {
			return Pushed{}, err
		}
		if why, err := check(w, commits); err != nil || why != "" {
			return Pushed{Refused: why}, err
		}
	}
	if p.Tree != "" {
		if local, err = c.commit(ctx, w, p, ref, local, who); err != nil {
			return Pushed{}, err
		}
	}
	out := Pushed{Head: local}
	if local == "" {
		return out, fmt.Errorf("%s has no branch %s", c.Name, p.Branch)
	}
	if remote != "" && !p.Flat {
		if in, err := w.IsAncestor(ctx, remote, local); err != nil {
			return out, err
		} else if !in {
			if out, err = c.others(ctx, w, p, local, remote, who); err != nil || out.Refused != "" {
				return out, err
			}
		}
	}
	if out.Head == remote {
		return out, nil
	}
	if err := c.git().Push(ctx, c.URL, out.Head, p.Branch, remote, p.Flat); err != nil {
		why := git.Refused(err)
		if why == "" || strings.Contains(why, "fetch first") || strings.Contains(why, "non-fast-forward") || strings.Contains(why, "stale info") {
			// Someone pushed meanwhile, so another try may do.
			return out, err
		}
		return Pushed{Refused: "GitHub refused the push to " + p.Branch + " of " + c.Name + ": " + why}, nil
	}
	_, err = w.Run(ctx, "update-ref", remoteRef(p.Branch), out.Head)
	return out, err
}

// commit makes the commit of the work, unless it is there already.
func (c Clone) commit(ctx context.Context, w git.Git, p core.Publication, ref, local string, who git.User) (string, error) {
	parents := []string{p.Parent}
	switch {
	case p.With != "" && p.Flat:
		parents = []string{p.With}
	case p.With != "":
		parents = append(parents, p.With)
	}
	if local != "" {
		tree, err := w.Tree(ctx, local)
		if err != nil {
			return "", err
		}
		before, err := w.Parents(ctx, local)
		if err != nil {
			return "", err
		}
		message, err := w.Message(ctx, local)
		if err != nil {
			return "", err
		}
		if tree == p.Tree && slices.Equal(before, parents) && message == strings.TrimSpace(p.Message) {
			return local, c.keepRef(c.Name, ref, local)
		}
	}
	commit, err := w.CommitTree(ctx, p.Tree, parents, p.Message, who)
	if err != nil {
		return "", err
	}
	if err := c.keepRef(c.Name, ref, local, commit); err != nil {
		return "", err
	}
	if err := w.Point(ctx, p.Branch, commit, local); err != nil {
		return "", err
	}
	return commit, c.keepRef(c.Name, ref, commit)
}

// OfOthers are the commits on the branch of an issue that another than the
// one with the email address committed: those up to head, after the one that
// the flow pushed last, or after the base.
func (c Clone) OfOthers(ctx context.Context, issue, last, head, email string) ([]string, error) {
	w := c.worktree(issue)
	from := last
	if from != "" {
		if in, err := w.IsAncestor(ctx, from, head); err != nil {
			return nil, err
		} else if !in {
			from = ""
		}
	}
	if from == "" {
		from = remoteRef(c.Base)
	}
	return w.CommitsNotBy(ctx, from, head, email)
}

// others takes in the commits that others pushed to the branch.
func (c Clone) others(ctx context.Context, w git.Git, p core.Publication, local, remote string, who git.User) (Pushed, error) {
	if on, err := w.Branch(ctx); err != nil || on != p.Branch {
		return Pushed{}, errors.Join(err, fmt.Errorf("the worktree of %s is not on %s", c.Name, p.Branch))
	}
	from, err := w.MergeBase(ctx, local, remote)
	if err != nil {
		return Pushed{}, err
	}
	commits, err := w.Commits(ctx, from, remote)
	if err != nil {
		return Pushed{}, err
	}
	if from == local {
		err = w.FastForward(ctx, remote)
	} else {
		var conflict bool
		if conflict, err = w.Merge(ctx, remote, "Merge branch '"+p.Branch+"'", who); conflict {
			return Pushed{Refused: fmt.Sprintf("the work conflicts with commits that others pushed to %s of %s", p.Branch, c.Name)}, err
		}
	}
	if err != nil {
		return Pushed{}, err
	}
	head, err := w.Commit(ctx, "HEAD")
	if err != nil {
		return Pushed{}, err
	}
	return Pushed{Head: head, Others: len(commits)}, c.keepRef(c.Name, "refs/heads/"+p.Branch, head)
}

// flat says why a branch cannot be made one commit: it would rewrite what
// others committed.
func (c Clone) flat(ctx context.Context, w git.Git, p core.Publication, remote string, who git.User) (string, error) {
	if remote == "" {
		return "", nil
	}
	from, err := w.MergeBase(ctx, remote, remoteRef(c.Base))
	if err != nil {
		return "", err
	}
	commits, err := w.CommitsNotBy(ctx, from, remote, who.Email)
	if err != nil || len(commits) == 0 {
		return "", err
	}
	email, err := w.Committer(ctx, commits[0])
	return fmt.Sprintf("%s of %s holds the commit %.12s of %s, which a rebase would rewrite", p.Branch, c.Name, commits[0], email), err
}

// TakeBase takes the newest commit of the base into the branch of an issue,
// as a commit that message gives, and pushes it. A conflict with it is left
// in the files of the worktree, for an agent. It gives a Head that is "" for
// a conflict, and the one that the branch is at for one that holds the base
// already.
func (c Clone) TakeBase(ctx context.Context, issue, branch, message string, flat bool, who git.User) (Pushed, error) {
	unlock, err := git.Lock(ctx, c.CloneLock(c.Name))
	if err != nil {
		return Pushed{}, err
	}
	defer unlock()
	if err := c.git().Fetch(ctx, c.URL); err != nil {
		return Pushed{}, err
	}
	w := c.worktree(issue)
	merging, err := w.Merging(ctx)
	if err != nil {
		return Pushed{}, err
	}
	if merging != "" {
		// An agent may have resolved some of it already.
		return Pushed{}, nil
	}
	on, err := w.Branch(ctx)
	if err != nil {
		return Pushed{}, err
	}
	st, err := w.State(ctx)
	if err != nil {
		return Pushed{}, err
	}
	if on != branch || st.Status != "" {
		return Pushed{}, fmt.Errorf("the worktree of %s is not on %s without changes", c.Name, branch)
	}
	base, err := w.Commit(ctx, remoteRef(c.Base))
	if err != nil {
		return Pushed{}, err
	}
	p := core.Publication{Branch: branch, Base: c.Base, Parent: st.Head, With: base, Flat: flat, Message: message}
	if in, err := w.IsAncestor(ctx, base, st.Head); err != nil {
		return Pushed{}, err
	} else if in {
		p.With, p.Flat = "", false
		return c.publish(ctx, issue, p, who, nil)
	}
	conflict, err := w.MergeStart(ctx, base)
	if err != nil || conflict {
		return Pushed{}, err
	}
	if p.Tree, err = w.Snapshot(ctx, st.Head); err != nil {
		return Pushed{}, err
	}
	return c.publish(ctx, issue, p, who, nil)
}

// Unpublished reports whether the branch of an issue holds commits in its
// worktree that are not published, as those of a run that was cut off.
func (c Clone) Unpublished(ctx context.Context, issue string, pub core.Published) (bool, error) {
	w := c.worktree(issue)
	on, err := w.Branch(ctx)
	if err != nil || on != pub.Branch {
		return false, err
	}
	head, err := w.Commit(ctx, "HEAD")
	if err != nil {
		return false, err
	}
	remote, err := w.Commit(ctx, remoteRef(pub.Branch))
	return head != pub.Head && head != remote, err
}

// GiveUp ends a merge that is not done in the worktree of an issue, and
// leaves the branch as it was.
func (c Clone) GiveUp(ctx context.Context, issue string) error {
	w := c.worktree(issue)
	merging, err := w.Merging(ctx)
	if err != nil || merging == "" {
		return err
	}
	_, err = w.Run(ctx, "merge", "--abort")
	return err
}

// Remove removes what the clone holds of an issue: its worktree, and its
// branch, whose commits are on the remote.
func (c Clone) Remove(ctx context.Context, issue, branch string) error {
	unlock, err := git.Lock(ctx, c.CloneLock(c.Name))
	if err != nil {
		return err
	}
	defer unlock()
	if branch == "" {
		if branch, err = c.worktree(issue).Branch(ctx); err != nil {
			// A worktree that is gone, or was never made.
			branch = ""
		}
	}
	g := c.git()
	if err := g.RemoveWorktree(ctx, c.RepoDir(issue, c.Name)); err != nil || branch == "" {
		return err
	}
	ref := "refs/heads/" + branch
	local, err := g.Commit(ctx, ref)
	if err != nil {
		return err
	}
	if local != "" {
		if _, err := g.Run(ctx, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	return c.keepRef(c.Name, ref)
}
