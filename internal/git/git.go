// Package git runs git for the clones and worktrees of the flow. It reads
// no configuration of the person who owns the machine, runs no hooks, and
// gives a token for each command through the environment, so that neither
// an argument, nor a remote, nor a file of the clone holds it.
package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/childenv"
)

// Git runs git in a clone or a worktree.
type Git struct {
	// Dir is the clone or the worktree.
	Dir string
	// Token is the token for GitHub, or "" for a command that needs none.
	Token string
	// Env are variables for git besides its own.
	Env []string
}

// Error is a git command that failed.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	name := ""
	for _, a := range e.Args {
		if !strings.HasPrefix(a, "-") {
			name = a
			break
		}
	}
	if e.Stderr == "" {
		return fmt.Sprintf("git %s: %v", name, e.Err)
	}
	return fmt.Sprintf("git %s: %s", name, e.Stderr)
}

func (e *Error) Unwrap() error { return e.Err }

// Run runs git with the arguments, and gives what it prints.
func (g Git) Run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.Dir
	cmd.Env = g.env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return stdout.String(), &Error{Args: args, Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
	return stdout.String(), nil
}

// config is the configuration of every command, over that of the clone.
func (g Git) config() [][2]string {
	c := [][2]string{
		{"credential.helper", ""},
		{"core.hooksPath", "/dev/null"},
		{"core.fsmonitor", "false"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"advice.detachedHead", "false"},
		// Signing would ask the person for whom the clone is.
		{"commit.gpgSign", "false"},
	}
	if g.Token != "" {
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + g.Token))
		c = append(c, [2]string{"http.https://github.com/.extraHeader", "Authorization: Basic " + basic})
	}
	return c
}

// env is the environment of git: that of the process, without what would
// point git elsewhere, and with the configuration.
func (g Git) env() []string {
	var env []string
	for _, kv := range childenv.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	env = append(env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if ca := os.Getenv("SSL_CERT_FILE"); ca != "" {
		// What the rest of the program trusts, git trusts.
		env = append(env, "GIT_SSL_CAINFO="+ca)
	}
	c := g.config()
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(c)))
	for i, kv := range c {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return append(env, g.Env...)
}

// Clone makes a bare clone of url at dir, or brings one that is there up to
// date. Its branches are refs/remotes/origin/*: refs/heads/* are those of
// the flow.
func Clone(ctx context.Context, dir, url, token string) error {
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return err
		}
		if _, err := (Git{}).Run(ctx, "init", "--quiet", "--bare", "--initial-branch=opstruss-flow", "--template=", dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if _, err := (Git{Dir: dir}).Run(ctx, "config", "remote.origin.url", url); err != nil {
		return err
	}
	return Git{Dir: dir, Token: token}.Fetch(ctx, url)
}

// Fetch brings the branches of url up to date in refs/remotes/origin/*.
func (g Git) Fetch(ctx context.Context, url string) error {
	_, err := g.Run(ctx, "fetch", "--quiet", "--prune", "--no-tags", "--no-write-fetch-head", url, "+refs/heads/*:refs/remotes/origin/*")
	return err
}

// Top is the folder of the repository that a folder is in: of its files, or
// its own for one without files.
func (g Git) Top(ctx context.Context) (string, error) {
	bare, err := g.line(ctx, "rev-parse", "--is-bare-repository")
	if err != nil {
		return "", err
	}
	if bare == "true" {
		return g.line(ctx, "rev-parse", "--absolute-git-dir")
	}
	return g.line(ctx, "rev-parse", "--show-toplevel")
}

// Origin is the address that the repository has for origin, or "".
func (g Git) Origin(ctx context.Context) (string, error) {
	url, err := g.line(ctx, "config", "--get", "remote.origin.url")
	if exitedWith(err, 1) {
		return "", nil
	}
	return url, err
}

// Worktree makes the worktree of an issue at path, in the clone g, at the
// newest commit of base, or brings one that holds no work yet there. It
// gives false for one that holds work, which stays as it is.
func (g Git) Worktree(ctx context.Context, path, base string) (fresh bool, err error) {
	ref := "refs/remotes/origin/" + base
	if _, err := g.Run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return false, fmt.Errorf("no branch %s", base)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); errors.Is(err, fs.ErrNotExist) {
		// What a folder that was removed by hand left in the clone.
		if _, err := g.Run(ctx, "worktree", "prune"); err != nil {
			return false, err
		}
		_, err = g.Run(ctx, "worktree", "add", "--quiet", "--detach", path, ref)
		return err == nil, err
	} else if err != nil {
		return false, err
	}
	w := Git{Dir: path}
	if _, err := w.Run(ctx, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		// On the branch of the issue.
		return false, nil
	}
	status, err := w.Run(ctx, "status", "--porcelain")
	if err != nil || status != "" {
		return false, err
	}
	if _, err := w.Run(ctx, "merge-base", "--is-ancestor", "HEAD", ref); err != nil {
		var ge *Error
		var ee *exec.ExitError
		if errors.As(err, &ge) && errors.As(ge.Err, &ee) && ee.ExitCode() == 1 {
			// Commits that the base does not have.
			return false, nil
		}
		return false, err
	}
	_, err = w.Run(ctx, "checkout", "--quiet", "--detach", ref)
	return err == nil, err
}

// RemoveWorktree removes the worktree of an issue, with what it holds.
func (g Git) RemoveWorktree(ctx context.Context, path string) error {
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	_, err := g.Run(ctx, "worktree", "prune")
	return err
}

// State is what a worktree holds: its commit, and what is not in it.
type State struct {
	Head string `json:"head"`
	// Status is git status, with the files that git does not track.
	Status string `json:"status"`
}

// State reads the state of a worktree.
func (g Git) State(ctx context.Context) (State, error) {
	head, err := g.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return State{}, err
	}
	status, err := g.Run(ctx, "status", "--porcelain", "--untracked-files=all")
	return State{Head: strings.TrimSpace(head), Status: status}, err
}

// Changed reports whether a worktree holds what the base does not have:
// commits, or changes that are in none.
func (g Git) Changed(ctx context.Context, base string) (bool, error) {
	st, err := g.State(ctx)
	if err != nil || st.Status != "" {
		return err == nil, err
	}
	n, err := g.Run(ctx, "rev-list", "--count", "refs/remotes/origin/"+base+"..HEAD")
	return strings.TrimSpace(n) != "0", err
}

// OnBranch reports whether a branch, of the remote or of the clone, has a
// commit.
func (g Git) OnBranch(ctx context.Context, commit string) (bool, error) {
	out, err := g.Run(ctx, "for-each-ref", "--count=1", "--contains", commit, "refs/remotes", "refs/heads")
	return strings.TrimSpace(out) != "", err
}

// Refs are the refs of a clone with their commits, without those of the
// remote.
func (g Git) Refs(ctx context.Context) (map[string]string, error) {
	out, err := g.Run(ctx, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		name, commit, ok := strings.Cut(line, " ")
		if ok && !strings.HasPrefix(name, "refs/remotes/") {
			refs[name] = commit
		}
	}
	return refs, nil
}

// Lock holds the lock of a clone in the file path: what changes the refs of
// a clone, or its worktrees, runs one at a time, also next to a program
// that a killed daemon left. It waits until ctx is done.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return func() { _ = f.Close() }, nil
		case !errors.Is(err, syscall.EWOULDBLOCK):
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
