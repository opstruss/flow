package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/git"
)

// CloneState is what is at the place of a clone.
type CloneState struct {
	// Missing is true when no clone is there.
	Missing bool
	// Origin is the address that it has for origin.
	Origin string
}

// State looks at the clone. One that a person has, at path, must be there,
// and be of the repository: its branches of origin become those of the
// repository.
func (c Clone) State(ctx context.Context) (CloneState, error) {
	dir, repo := c.CloneDir(c.Config, c.Name), c.Config.Repos[c.Name]
	if repo.Path == "" {
		if _, err := os.Stat(filepath.Join(dir, "HEAD")); errors.Is(err, fs.ErrNotExist) {
			return CloneState{Missing: true}, nil
		} else if err != nil {
			return CloneState{}, err
		}
		origin, err := c.git().Origin(ctx)
		return CloneState{Origin: origin}, err
	}
	named := fmt.Sprintf("%s, which repos.%s.path names", dir, c.Name)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return CloneState{}, fmt.Errorf("%s, is not there: clone %s there, or leave path out", named, repo.URL)
	} else if err != nil {
		return CloneState{}, err
	}
	top, err := c.git().Top(ctx)
	if err != nil {
		return CloneState{}, fmt.Errorf("%s, is no clone: %w", named, err)
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil {
		return CloneState{}, err
	} else if real != top {
		return CloneState{}, fmt.Errorf("%s, is no clone, but a folder in the one at %s", named, top)
	}
	origin, err := c.git().Origin(ctx)
	if err != nil {
		return CloneState{}, err
	}
	if other, name, err := config.ParseRepoURL(origin); err == nil {
		owner, want, _ := config.ParseRepoURL(repo.URL)
		if !strings.EqualFold(other+"/"+name, owner+"/"+want) {
			return CloneState{}, fmt.Errorf("%s, is a clone of %s/%s, and its branches of origin would become those of %s/%s: clone that one", named, other, name, owner, want)
		}
	}
	return CloneState{Origin: origin}, nil
}

// Make makes the clone, or brings the branches of one that is there up to
// date.
func (c Clone) Make(ctx context.Context) error {
	unlock, err := git.Lock(ctx, c.CloneLock(c.Name))
	if err != nil {
		return err
	}
	defer unlock()
	if c.Config.Repos[c.Name].Path != "" {
		return c.git().Fetch(ctx, c.URL)
	}
	return git.Clone(ctx, c.CloneDir(c.Config, c.Name), c.URL, c.Token)
}
