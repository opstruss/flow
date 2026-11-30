package workspace

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/git"
)

// guard is what a stage must leave as it is: the worktrees, for a role that
// reads code, and the settings and skills of the role, which would let its
// next step do more.
type guard struct {
	Repos map[string]git.State `json:"repos"`
	// Agent is the digest of each folder with skills and settings.
	Agent map[string]string `json:"agent"`
}

// envFile holds the env of the agent while it runs; see the runner.
const envFile = "settings.local.json"

// agentDigests are the digests of the folders with skills and settings.
func (r Role) agentDigests() (map[string]string, error) {
	digests := map[string]string{}
	var err error
	for _, dir := range agentDirs {
		if digests[dir], err = treeDigest(filepath.Join(r.Dir(), dir), func(rel string) bool { return rel == envFile }); err != nil {
			return nil, err
		}
	}
	return digests, nil
}

// guard is what the role must leave as it is from here on. An attempt that
// goes on keeps what it had to leave before: what it changed stays a change
// until a person takes it back. Only the flow moves a worktree, and only to
// commits that a branch has.
func (r Role) guard(before *guard) (guard, error) {
	g := guard{Repos: map[string]git.State{}}
	var err error
	if g.Agent, err = r.agentDigests(); err != nil || r.role().Code == "write" {
		return g, err
	}
	ctx := context.Background()
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		w := git.Git{Dir: r.RepoDir(r.Issue, name)}
		st, err := w.State(ctx)
		if err != nil {
			return g, err
		}
		if before != nil {
			if old, ok := before.Repos[name]; ok {
				st.Status = old.Status
				if known, err := w.OnBranch(ctx, st.Head); err != nil {
					return g, err
				} else if !known {
					st.Head = old.Head
				}
			}
		}
		g.Repos[name] = st
	}
	return g, nil
}

// Check says what the stage changed that its role may not.
func (r Role) Check(ctx context.Context) error {
	k, err := r.kept()
	if err != nil {
		return err
	}
	var bad []string
	digests, err := r.agentDigests()
	if err != nil {
		return err
	}
	for _, dir := range agentDirs {
		if digests[dir] != k.Guard.Agent[dir] {
			bad = append(bad, "the settings or skills in "+dir+" of the role "+r.Stage.Role)
		}
	}
	if r.role().Code != "write" {
		for _, name := range slices.Sorted(maps.Keys(k.Guard.Repos)) {
			st, err := git.Git{Dir: r.RepoDir(r.Issue, name)}.State(ctx)
			if err != nil {
				return err
			}
			before := k.Guard.Repos[name]
			if st.Head != before.Head {
				bad = append(bad, "the commit of "+name)
			}
			if files := changed(before.Status, st.Status); len(files) > 0 {
				bad = append(bad, "in "+name+": "+strings.Join(files, ", "))
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		refs, err := r.strayRefs(ctx, name)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			bad = append(bad, "the refs of "+name+": "+strings.Join(refs, ", "))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("the role %s changed what it may not: %s", r.Stage.Role, strings.Join(bad, "; "))
	}
	return nil
}

// changed are the lines of git status that only one of two has.
func changed(before, after string) []string {
	count := map[string]int{}
	for _, l := range strings.Split(before, "\n") {
		count[l]--
	}
	for _, l := range strings.Split(after, "\n") {
		count[l]++
	}
	var out []string
	for l, n := range count {
		if n != 0 && l != "" {
			out = append(out, strings.TrimSpace(l))
		}
	}
	slices.Sort(out)
	return out
}

// refsFile keeps the refs that the flow made in a clone of its own, under
// the lock of the clone.
func (d Dirs) refsFile(name string) string { return filepath.Join(d.Work, "locks", name+".refs.json") }

// keepRef keeps that the flow puts a ref of a clone at one of the commits,
// or removes it, for none. The one that it is at is among them until the
// other is there, so that a program that is killed in between leaves no ref
// that the flow does not know.
func (d Dirs) keepRef(name, ref string, commits ...string) error {
	made := map[string][]string{}
	if err := readJSON(d.refsFile(name), &made); err != nil {
		return err
	}
	if made[ref] = slices.DeleteFunc(slices.Clone(commits), func(c string) bool { return c == "" }); len(made[ref]) == 0 {
		delete(made, ref)
	}
	return writeJSON(d.refsFile(name), made)
}

// strayRefs are the refs of a clone that the flow did not make, or that
// point elsewhere than it made them. The branch of an issue may hold commits
// of its agent, which the flow makes its own. The clone of a person at a
// path has refs of theirs, which are left.
func (r Role) strayRefs(ctx context.Context, name string) ([]string, error) {
	if r.Config.Repos[name].Path != "" {
		return nil, nil
	}
	unlock, err := git.Lock(ctx, r.CloneLock(name))
	if err != nil {
		return nil, err
	}
	defer unlock()
	made := map[string][]string{}
	if err := readJSON(r.refsFile(name), &made); err != nil {
		return nil, err
	}
	g := git.Git{Dir: r.CloneDir(r.Config, name)}
	refs, err := g.Refs(ctx)
	if err != nil {
		return nil, err
	}
	var stray []string
	for ref, commit := range refs {
		known := slices.Contains(made[ref], commit)
		for _, c := range made[ref] {
			if known {
				break
			}
			// One that the clone lost is of no use here.
			if in, err := g.IsAncestor(ctx, c, commit); err == nil {
				known = in
			}
		}
		if !known {
			stray = append(stray, ref)
		}
	}
	slices.Sort(stray)
	return stray, nil
}
