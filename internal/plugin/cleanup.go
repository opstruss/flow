package plugin

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/workspace"
)

// The tasks of the plugin core that remove what is left of an issue.
func init() {
	maps.Copy(tasks["core"], map[string]task{
		"folders": coreFolders,
		"remove":  coreRemove,
	})
}

// leftOf reads the issue of a task that removes what is left of it.
func (c *Call) leftOf() (workspace.Dirs, string, error) {
	var d workspace.Dirs
	cfg, err := c.Config()
	if err != nil {
		return d, "", err
	}
	var issue string
	if err := c.inputs(map[string]any{"issue": &issue, "root": &d.Root}); err != nil {
		return d, "", err
	}
	if !core.IsIssueKey(issue) {
		return d, "", fmt.Errorf("%q is not the key of an issue", issue)
	}
	d.Work, err = workDir(cfg, d.Root)
	return d, issue, err
}

// coreFolders gives the folders of the roles of an issue, which the runner
// knows. No program of a stage works in them any more.
func coreFolders(c *Call) error {
	d, issue, err := c.leftOf()
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	unlock, err := d.Lock(ctx, issue, os.Getenv("OPSTRUSS_RUN"), c.Log)
	if err != nil {
		return err
	}
	defer unlock()
	folders := []string{}
	entries, err := os.ReadDir(filepath.Join(d.IssueDir(issue), "roles"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			folders = append(folders, d.RoleDir(issue, e.Name()))
		}
	}
	return c.WriteOutputs(map[string]any{"folders": folders})
}

// coreRemove removes the folder of an issue, whose worktrees are removed
// already, and puts its official record in the archive.
func coreRemove(c *Call) error {
	d, issue, err := c.leftOf()
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	unlock, err := d.Lock(ctx, issue, os.Getenv("OPSTRUSS_RUN"), c.Log)
	if err != nil {
		return err
	}
	defer unlock()
	if err := d.Archive(issue); err != nil {
		return err
	}
	c.logf("removing %s", d.IssueDir(issue))
	return os.RemoveAll(d.IssueDir(issue))
}
