// Package catalog keeps the catalog of OpsTruss Flow in a workspace, where
// OpsTruss reads it: OpsTruss fetches no catalog but its own.
package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	flow "github.com/opstruss/flow"
	"github.com/opstruss/flow/internal/version"
)

// Dir is the folder of the catalog in a workspace, which is of the program:
// nothing else is in it.
const Dir = ".opstruss-flow"

// Uses is how opstruss.yaml names it.
const Uses = "./" + Dir

const readme = `# The catalog of OpsTruss Flow %[1]s

` + "`opstruss-flow init` wrote it, and `opstruss-flow upgrade` writes it anew: what\n" +
	"is changed here is lost then. `opstruss.yaml` uses it as `flow`, and it runs\n" +
	"opstruss-flow %[1]s.\n"

// files are the files of the catalog of this version, by their paths in Dir.
func files() (map[string][]byte, error) {
	all := map[string][]byte{"README.md": fmt.Appendf(nil, readme, version.Version)}
	err := fs.WalkDir(flow.Catalog, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		all[path], err = flow.Catalog.ReadFile(path)
		return err
	})
	return all, err
}

// State is what a workspace has of the catalog.
type State struct {
	// Missing is true when it has none.
	Missing bool
	// Version is the version of the one that it has, or "" when that is not
	// to be told.
	Version string
	// Same is true when that is the one of this version, as it is.
	Same bool
}

// of finds the version of a catalog in the calls of its manifests.
var of = regexp.MustCompile(`run: \[opstruss-flow, plugin, --catalog, ([^,\]\s]+),`)

// Look looks at the catalog of the workspace at root.
func Look(root string) (State, error) {
	dir := filepath.Join(root, Dir)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return State{Missing: true}, nil
	} else if err != nil {
		return State{}, err
	}
	all, err := files()
	if err != nil {
		return State{}, err
	}
	st := State{Same: true}
	for path, want := range all {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return State{}, err
		}
		st.Same = st.Same && err == nil && bytes.Equal(b, want)
		if path == "plugins/core/opstruss.plugin.yaml" {
			if m := of.FindSubmatch(b); m != nil {
				st.Version = string(m[1])
			}
		}
	}
	return st, nil
}

// Write puts the catalog of this version into the workspace at root, in
// place of the one that is there.
func Write(root string) error {
	all, err := files()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, Dir)
	tmp, old := dir+".new", dir+".old"
	for _, d := range []string{tmp, old} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	for path, b := range all {
		file := filepath.Join(tmp, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, b, 0o644); err != nil {
			return err
		}
	}
	// A daemon may read it meanwhile.
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return err
	}
	return os.RemoveAll(old)
}
