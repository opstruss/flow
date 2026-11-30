// Package workspace holds the folders that the flow works in: of the
// workspace, specs/<issue>/ and what a person writes for the agents; of
// work_dir, the clones, and the folder of each issue with its worktrees,
// the folders of its roles, and what the flow keeps of it.
package workspace

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/config"
)

// Dirs are the folders of a workspace.
type Dirs struct {
	// Root is the workspace, and Work its work_dir.
	Root, Work string
}

// CloneDir is the clone of a repository: the one at its path, or one of the
// flow.
func (d Dirs) CloneDir(cfg *config.Config, name string) string {
	if p := cfg.Repos[name].Path; p != "" {
		switch {
		case strings.HasPrefix(p, "~/"):
			return filepath.Join(os.Getenv("HOME"), p[2:])
		case filepath.IsAbs(p):
			return filepath.Clean(p)
		}
		return filepath.Join(d.Root, p)
	}
	return filepath.Join(d.Work, "repos", name)
}

// CloneLock is the file of the lock of a clone.
func (d Dirs) CloneLock(name string) string { return filepath.Join(d.Work, "locks", name+".lock") }

// IssueDir is the folder of an issue, for all its stages.
func (d Dirs) IssueDir(issue string) string { return filepath.Join(d.Work, "worktrees", issue) }

// RepoDir is the worktree of a repository for an issue.
func (d Dirs) RepoDir(issue, name string) string {
	return filepath.Join(d.IssueDir(issue), "repos", name)
}

// RoleDir is the folder that the agent of a role works in.
func (d Dirs) RoleDir(issue, role string) string {
	return filepath.Join(d.IssueDir(issue), "roles", role)
}

// OwnDir is what the flow keeps of an issue, which no agent reads.
func (d Dirs) OwnDir(issue string) string { return filepath.Join(d.IssueDir(issue), ".flow") }

// SpecsDir is the official record of an issue, in the workspace.
func (d Dirs) SpecsDir(issue string) string { return filepath.Join(d.Root, "specs", issue) }

// archiveDir is the folder of the official records of issues that are over.
const archiveDir = "archive"

// Archive puts the official record of an issue in the archive, next to
// those that are there of an issue that was over before.
func (d Dirs) Archive(issue string) error {
	from := d.SpecsDir(issue)
	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	dir := filepath.Join(d.Root, "specs", archiveDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for n := 1; ; n++ {
		to := filepath.Join(dir, issue)
		if n > 1 {
			to += "-" + strconv.Itoa(n)
		}
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			return os.Rename(from, to)
		} else if err != nil {
			return err
		}
	}
}

// holder is who holds the lock of an issue, in its file.
type holder struct {
	Run   string `json:"run"`
	Group int    `json:"group"`
}

// Lock holds the folder of an issue for a program of the run: one works in
// it at a time. A program of another run that still holds it was left by a
// daemon that was killed, since the claim of the issue is of this run now;
// it is killed, with the programs that it started, and not its worker,
// which Orca runs.
func (d Dirs) Lock(ctx context.Context, issue, run string, log io.Writer) (unlock func(), err error) {
	path := filepath.Join(d.OwnDir(issue), "lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, err
		}
		var h holder
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &h) == nil &&
			h.Run != "" && h.Run != run && h.Group > 1 && h.Group != syscall.Getpgrp() {
			_, _ = fmt.Fprintf(log, "killing the program that the run %s left in the folder of %s\n", h.Run, issue)
			_ = syscall.Kill(-h.Group, syscall.SIGKILL)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("waiting for the folder of %s: %w", issue, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	b, err := json.Marshal(holder{Run: run, Group: syscall.Getpgrp()})
	if err == nil {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.WriteAt(b, 0)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = f.Truncate(0)
		_ = f.Close()
	}, nil
}

// Slot is the number of the folder of an issue: the least one that no other
// folder has, which the folder keeps until it goes, so that what setup
// makes outside the folder, as a database, is the one that check finds.
func (d Dirs) Slot(issue string) (int, error) {
	path := filepath.Join(d.OwnDir(issue), "slot")
	if n, err := readSlot(path); err == nil {
		return n, nil
	}
	all := filepath.Join(d.Work, "worktrees")
	if err := os.MkdirAll(d.OwnDir(issue), 0o755); err != nil {
		return 0, err
	}
	lock, err := os.OpenFile(filepath.Join(all, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return 0, err
	}
	used := map[int]bool{}
	entries, err := os.ReadDir(all)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		if n, err := readSlot(filepath.Join(all, e.Name(), ".flow", "slot")); err == nil {
			used[n] = true
		}
	}
	n := 1
	for used[n] {
		n++
	}
	return n, os.WriteFile(path, []byte(strconv.Itoa(n)+"\n"), 0o600)
}

func readSlot(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

// readJSON reads a file of the flow into v, and leaves v as it is for one
// that is not there.
func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// writeJSON writes a file of the flow whole.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
