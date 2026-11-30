package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/opstruss/flow/internal/config"
)

// IssueFolders gives the issues of the team with a folder in work_dir,
// work. A folder of another team is left out, so that it stays when the
// file names another team.
func IssueFolders(work, team string) (map[string]bool, error) {
	entries, err := os.ReadDir(filepath.Join(work, "worktrees"))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	folders := map[string]bool{}
	for _, e := range entries {
		if name := e.Name(); e.IsDir() && IsIssueKey(name) && strings.HasPrefix(name, team+"-") {
			folders[name] = true
		}
	}
	return folders, nil
}

// Documents gives the documents that specs/<issue>/ of the workspace at
// root holds, by the names that requires takes; an empty file is none.
func Documents(root, issue string) map[string]bool {
	have := map[string]bool{}
	for _, d := range config.Documents {
		info, err := os.Stat(filepath.Join(root, "specs", issue, d+".md"))
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			have[d] = true
		}
	}
	return have
}
