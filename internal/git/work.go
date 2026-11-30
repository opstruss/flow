package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// User is the author of a commit.
type User struct {
	Name, Email string
}

// as is git with the user as the author of what it commits.
func (g Git) as(u User) Git {
	date := time.Now().UTC().Format(time.RFC3339)
	g.Env = append(append([]string(nil), g.Env...),
		"GIT_AUTHOR_NAME="+u.Name, "GIT_AUTHOR_EMAIL="+u.Email, "GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_NAME="+u.Name, "GIT_COMMITTER_EMAIL="+u.Email, "GIT_COMMITTER_DATE="+date)
	return g
}

// line runs git, and gives what it prints without the spaces around it.
func (g Git) line(ctx context.Context, args ...string) (string, error) {
	out, err := g.Run(ctx, args...)
	return strings.TrimSpace(out), err
}

// exitedWith reports whether git ended with the exit status.
func exitedWith(err error, status int) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == status
}

// Commit is the commit of a ref, or "" for one that is not there.
func (g Git) Commit(ctx context.Context, ref string) (string, error) {
	out, err := g.line(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if exitedWith(err, 1) {
		return "", nil
	}
	return out, err
}

// Tree is the tree of a commit.
func (g Git) Tree(ctx context.Context, commit string) (string, error) {
	return g.line(ctx, "rev-parse", "--verify", commit+"^{tree}")
}

// Parents are the parents of a commit.
func (g Git) Parents(ctx context.Context, commit string) ([]string, error) {
	out, err := g.line(ctx, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return nil, err
	}
	return strings.Fields(out)[1:], nil
}

// Message is the message of a commit.
func (g Git) Message(ctx context.Context, commit string) (string, error) {
	return g.line(ctx, "log", "-1", "--format=%B", commit)
}

// IsAncestor reports whether a commit is in the history of another.
func (g Git) IsAncestor(ctx context.Context, commit, of string) (bool, error) {
	_, err := g.Run(ctx, "merge-base", "--is-ancestor", commit, of)
	if exitedWith(err, 1) {
		return false, nil
	}
	return err == nil, err
}

// MergeBase is the last commit that two have in common, or "" for none.
func (g Git) MergeBase(ctx context.Context, a, b string) (string, error) {
	out, err := g.line(ctx, "merge-base", a, b)
	if exitedWith(err, 1) {
		return "", nil
	}
	return out, err
}

// Branch is the branch that a worktree is on, or "" for none.
func (g Git) Branch(ctx context.Context) (string, error) {
	out, err := g.line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if exitedWith(err, 1) {
		return "", nil
	}
	return out, err
}

// Commits are the commits of a range, the oldest first.
func (g Git) Commits(ctx context.Context, from, to string) ([]string, error) {
	out, err := g.line(ctx, "rev-list", "--reverse", from+".."+to)
	return strings.Fields(out), err
}

// CommitsNotBy are the commits of a range that another than the one with the
// email address committed, the oldest first.
func (g Git) CommitsNotBy(ctx context.Context, from, to, email string) ([]string, error) {
	out, err := g.line(ctx, "log", "--reverse", "--format=%H %ce", from+".."+to)
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, l := range strings.Split(out, "\n") {
		if commit, by, ok := strings.Cut(l, " "); ok && by != email {
			commits = append(commits, commit)
		}
	}
	return commits, nil
}

// Committer is the email address of who committed a commit.
func (g Git) Committer(ctx context.Context, commit string) (string, error) {
	return g.line(ctx, "log", "-1", "--format=%ce", commit)
}

// Snapshot writes the files of a worktree as a tree, with those that git
// ignores left out, and gives it. The worktree, its index, and its branch
// stay as they are.
func (g Git) Snapshot(ctx context.Context, parent string) (string, error) {
	dir, err := os.MkdirTemp("", "opstruss-flow-index-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	g.Env = append(append([]string(nil), g.Env...), "GIT_INDEX_FILE="+filepath.Join(dir, "index"))
	if _, err := g.Run(ctx, "read-tree", parent); err != nil {
		return "", err
	}
	if _, err := g.Run(ctx, "add", "--all", "--", ":/"); err != nil {
		return "", err
	}
	return g.line(ctx, "write-tree")
}

// Nested are the paths of a tree that are repositories of their own, and
// that another does not have.
func (g Git) Nested(ctx context.Context, from, to string) ([]string, error) {
	out, err := g.Run(ctx, "diff-tree", "-r", "-z", "--no-renames", "--diff-filter=AMT", from, to)
	if err != nil {
		return nil, err
	}
	var paths []string
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if modes := strings.Fields(strings.TrimPrefix(fields[i], ":")); len(modes) > 1 && modes[1] == "160000" && modes[0] != "160000" {
			paths = append(paths, fields[i+1])
		}
	}
	return paths, nil
}

// CommitTree makes a commit of a tree.
func (g Git) CommitTree(ctx context.Context, tree string, parents []string, message string, who User) (string, error) {
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	return g.as(who).line(ctx, append(args, "-m", strings.TrimSpace(message))...)
}

// Point puts a worktree, which holds the files of a commit, on the branch
// at the commit. The branch was at the commit before, or not there for "".
func (g Git) Point(ctx context.Context, branch, commit, before string) error {
	ref := "refs/heads/" + branch
	if before == "" {
		before = strings.Repeat("0", len(commit))
	}
	if _, err := g.Run(ctx, "update-ref", ref, commit, before); err != nil {
		return err
	}
	// What an unfinished merge keeps is of no use once its commit is there.
	if merging, err := g.Merging(ctx); err != nil {
		return err
	} else if merging != "" {
		if _, err := g.Run(ctx, "merge", "--quit"); err != nil {
			return err
		}
	}
	if _, err := g.Run(ctx, "symbolic-ref", "HEAD", ref); err != nil {
		return err
	}
	_, err := g.Run(ctx, "reset", "--quiet")
	return err
}

// Merging is the commit that a merge in the worktree takes in, which is not
// done, or "".
func (g Git) Merging(ctx context.Context) (string, error) {
	return g.Commit(ctx, "MERGE_HEAD")
}

// Merge merges a commit into the branch of a worktree that has no changes,
// as a commit of the user, and gives true for a conflict, which leaves the
// worktree as it was.
func (g Git) Merge(ctx context.Context, commit, message string, who User) (conflict bool, err error) {
	if conflict, err = g.merge(ctx, who, "--no-ff", "-m", message, commit); conflict {
		_, err = g.Run(ctx, "merge", "--abort")
	}
	return conflict, err
}

// MergeStart merges a commit into the files of a worktree that has no
// changes, without a commit, and gives true for a conflict, which is left
// in the files.
func (g Git) MergeStart(ctx context.Context, commit string) (conflict bool, err error) {
	return g.merge(ctx, User{Name: "flow", Email: "flow@localhost"}, "--no-ff", "--no-commit", commit)
}

func (g Git) merge(ctx context.Context, who User, args ...string) (conflict bool, err error) {
	if _, err = g.as(who).Run(ctx, append([]string{"merge", "--quiet", "--no-edit", "--no-verify"}, args...)...); err == nil {
		return false, nil
	}
	files, uerr := g.Conflicts(ctx)
	if uerr != nil || len(files) == 0 {
		return false, err
	}
	return true, nil
}

// Conflicts are the files of a worktree that conflict in a merge.
func (g Git) Conflicts(ctx context.Context) ([]string, error) {
	out, err := g.Run(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

// FastForward brings a worktree that has no changes to a later commit of
// its branch.
func (g Git) FastForward(ctx context.Context, commit string) error {
	_, err := g.Run(ctx, "merge", "--quiet", "--ff-only", commit)
	return err
}

// Push pushes a commit to a branch of url. before is the commit that the
// branch is at there, or "" for a branch that is new. force replaces what
// is there, as long as it is before.
func (g Git) Push(ctx context.Context, url, commit, branch, before string, force bool) error {
	ref := "refs/heads/" + branch
	args := []string{"push", "--quiet", "--no-verify"}
	if force || before == "" {
		args = append(args, "--force-with-lease="+ref+":"+before)
	}
	_, err := g.Run(ctx, append(args, url, commit+":"+ref)...)
	return err
}

// Refused says why the other side refused a push, which another try would
// not change, or "".
func Refused(err error) string {
	var ge *Error
	if !errors.As(err, &ge) || !strings.Contains(ge.Stderr, "rejected]") && !strings.Contains(ge.Stderr, "[remote rejected") {
		return ""
	}
	return ge.Stderr
}

// Show is a file of a commit, or false for one that is not there.
func (g Git) Show(ctx context.Context, commit, path string) (string, bool, error) {
	out, err := g.Run(ctx, "cat-file", "blob", fmt.Sprintf("%s:%s", commit, path))
	if exitedWith(err, 128) {
		return "", false, nil
	}
	return out, err == nil, err
}

// Names are the files and folders of a folder of a commit, or of its root
// for "". A folder that is not there has none.
func (g Git) Names(ctx context.Context, commit, dir string) ([]string, error) {
	at := commit
	if dir != "" {
		at += ":" + dir
	}
	out, err := g.Run(ctx, "ls-tree", "-z", "--name-only", at)
	if exitedWith(err, 128) || out == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), err
}
