package orca

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/runner"
)

// usage counts the tokens of the step from the transcripts of the agent:
// Orca does not report them. It is empty when the transcripts cannot be
// read, which is logged and does not fail the step.
func (r *Runner) usage(ctx context.Context, folder, kind string, since time.Time) runner.Usage {
	var u runner.Usage
	var err error
	switch kind {
	case "claude":
		var home string
		if home, err = r.claudeHome(ctx); err == nil {
			u, err = claudeUsage(home, folder, since)
		}
	case "codex":
		home := os.Getenv("CODEX_HOME")
		if home == "" {
			home = filepath.Join(os.Getenv("HOME"), ".codex")
		}
		u, err = codexUsage(home, folder, since)
	default:
		return runner.Usage{}
	}
	if err != nil {
		r.logf("could not count the tokens of the step: %v", err)
		return runner.Usage{}
	}
	return u
}

// claudeHome is the config of the Claude Code that Orca starts workers
// with: the home of the active account of Orca, or the sign-in of the
// system.
func (r *Runner) claudeHome(ctx context.Context) (string, error) {
	var res struct {
		Accounts []struct {
			ID   string `json:"id"`
			Home string `json:"home"`
		} `json:"accounts"`
		ActiveAccountID   string `json:"activeAccountId"`
		SystemDefaultHome string `json:"systemDefaultHome"`
	}
	// account list refuses --environment: it reads this machine.
	if err := r.call(ctx, &res, "account", "list", "--agent", "claude"); err != nil {
		return "", err
	}
	for _, a := range res.Accounts {
		if a.ID == res.ActiveAccountID && a.Home != "" {
			return a.Home, nil
		}
	}
	if res.SystemDefaultHome == "" {
		return "", os.ErrNotExist
	}
	return res.SystemDefaultHome, nil
}

var notAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeUsage sums message.usage of the messages that Claude Code wrote
// in the folder since the time. A message may be written on several lines
// while it streams, so each id counts once, with its last line.
func claudeUsage(home, folder string, since time.Time) (runner.Usage, error) {
	dir := filepath.Join(home, "projects", notAlnum.ReplaceAllString(folder, "-"))
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	type line struct {
		Type      string    `json:"type"`
		UUID      string    `json:"uuid"`
		Timestamp time.Time `json:"timestamp"`
		Message   *struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage *struct {
				Input      int64 `json:"input_tokens"`
				Output     int64 `json:"output_tokens"`
				CacheRead  int64 `json:"cache_read_input_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	type counted struct {
		model string
		t     runner.Tokens
	}
	byID := map[string]counted{}
	for _, f := range files {
		if fi, err := os.Stat(f); err != nil || fi.ModTime().Before(since) {
			continue
		}
		err := eachLine(f, func(b []byte) {
			var l line
			if json.Unmarshal(b, &l) != nil || l.Type != "assistant" || l.Message == nil || l.Message.Usage == nil || l.Timestamp.Before(since) {
				return
			}
			id := l.Message.ID
			if id == "" {
				id = l.UUID
			}
			u := l.Message.Usage
			byID[id] = counted{l.Message.Model, runner.Tokens{Messages: 1, Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}}
		})
		if err != nil {
			return nil, err
		}
	}
	usage := runner.Usage{}
	for _, c := range byID {
		usage.Add(runner.Usage{c.model: c.t})
	}
	return usage, nil
}

// codexUsage sums last_token_usage of the token_count events of the
// sessions of Codex in the folder since the time.
func codexUsage(home, folder string, since time.Time) (runner.Usage, error) {
	usage := runner.Usage{}
	type event struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Payload   struct {
			Type  string `json:"type"`
			Cwd   string `json:"cwd"`
			Model string `json:"model"`
			Info  *struct {
				Last *struct {
					Input       int64 `json:"input_tokens"`
					CachedInput int64 `json:"cached_input_tokens"`
					Output      int64 `json:"output_tokens"`
				} `json:"last_token_usage"`
			} `json:"info"`
		} `json:"payload"`
	}
	root := filepath.Join(home, "sessions")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == root {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.ModTime().Before(since) {
			return nil
		}
		mine, model := false, "codex"
		sum := runner.Tokens{}
		err = eachLine(path, func(b []byte) {
			var e event
			if json.Unmarshal(b, &e) != nil {
				return
			}
			switch {
			case e.Type == "session_meta":
				mine = samePath(e.Payload.Cwd, folder)
			case e.Type == "turn_context" && e.Payload.Model != "":
				model = e.Payload.Model
			case e.Payload.Type == "token_count" && e.Payload.Info != nil && e.Payload.Info.Last != nil && !e.Timestamp.Before(since):
				l := e.Payload.Info.Last
				sum.Messages++
				sum.Input += l.Input - l.CachedInput
				sum.CacheRead += l.CachedInput
				sum.Output += l.Output
			}
		})
		if err == nil && mine && sum.Messages > 0 {
			usage.Add(runner.Usage{model: sum})
		}
		return err
	})
	return usage, err
}

// eachLine calls fn with each line of a file.
func eachLine(path string, fn func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		fn(sc.Bytes())
	}
	return sc.Err()
}
