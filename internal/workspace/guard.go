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
	Repos  map[string]git.State `json:"repos"`
	Claude string               `json:"claude"`
}

// envFile holds the env of the agent while it runs; see the runner.
const envFile = "settings.local.json"

func (r Role) claudeDigest() (string, error) {
	return treeDigest(filepath.Join(r.Dir(), ".claude"), func(rel string) bool { return rel == envFile })
}

func (r Role) guard() (guard, error) {
	g := guard{Repos: map[string]git.State{}}
	var err error
	if g.Claude, err = r.claudeDigest(); err != nil || r.role().Code == "write" {
		return g, err
	}
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		if g.Repos[name], err = (git.Git{Dir: r.RepoDir(r.Issue, name)}).State(context.Background()); err != nil {
			return g, err
		}
	}
	return g, nil
}

// Check says what the stage changed that its role may not.
func (r Role) Check(ctx context.Context) error {
	var k kept
	if err := readJSON(r.keptFile(), &k); err != nil {
		return err
	}
	var bad []string
	claude, err := r.claudeDigest()
	if err != nil {
		return err
	}
	if claude != k.Guard.Claude {
		bad = append(bad, "the settings or skills in .claude of the role "+r.Stage.Role)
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

// strayRefs are the refs of a clone that the flow did not make, or that
// point elsewhere than it made them. The clone of a person at a path has
// refs of theirs, which are left.
func (r Role) strayRefs(ctx context.Context, name string) ([]string, error) {
	if r.Config.Repos[name].Path != "" {
		return nil, nil
	}
	unlock, err := git.Lock(ctx, r.CloneLock(name))
	if err != nil {
		return nil, err
	}
	defer unlock()
	made := map[string]string{}
	if err := readJSON(r.refsFile(name), &made); err != nil {
		return nil, err
	}
	refs, err := git.Git{Dir: r.CloneDir(r.Config, name)}.Refs(ctx)
	if err != nil {
		return nil, err
	}
	var stray []string
	for ref, commit := range refs {
		if made[ref] != commit {
			stray = append(stray, ref)
		}
	}
	slices.Sort(stray)
	return stray, nil
}
