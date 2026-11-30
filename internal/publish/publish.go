// Package publish checks what the flow is about to publish: the names of
// branches, commits, pull requests, reviews, and code. What an agent knows
// of the issue, its tracker, and the flow stays out of the repositories.
//
// The hard list holds what is never published: the keys of issues that the
// agents saw, the tracker, and the values of secrets. The soft list holds
// what is most likely a word on the flow, and publish.allow excepts text
// from it. Patterns are regular expressions of Go, so their time is linear
// in the text of an agent.
package publish

import (
	"encoding/base64"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
)

// The surfaces that are checked; config.Surfaces lists them.
const (
	Branch = "branch"
	Commit = "commit"
	Pull   = "pr"
	Review = "review"
	Code   = "code"
)

// Found is something that may not be published.
type Found struct {
	// Where is its place, as a file with its line.
	Where string
	// What says what it is, with the text, unless that is secret.
	What string
}

func (f Found) String() string { return f.Where + ": " + f.What }

// Input is what the checks are made of.
type Input struct {
	Config *config.Config
	// Keys are the keys of the issues that the agents saw, and Teams those
	// of the teams of the tracker.
	Keys, Teams []string
	// Secrets are the values of the secrets that the flow holds, by name.
	Secrets map[string]string
}

// Checker checks text before it is published.
type Checker struct {
	hard  []pattern
	soft  []pattern
	deny  []pattern
	allow []allowed
	// secrets are the forms of the value of each secret.
	secrets map[string][]string
	protect []*regexp.Regexp
	globs   []string
}

// pattern is one that may not match.
type pattern struct {
	// name is that of a soft pattern, and what says what matches.
	name, what string
	re         *regexp.Regexp
	// group is the part of the match that counts.
	group int
	// in are the surfaces it is for, or none for all.
	in []string
}

// allowed is an exception from the soft list.
type allowed struct {
	text, builtin string
	path          *regexp.Regexp
	in            []string
}

func on(in []string, surface string) bool { return len(in) == 0 || slices.Contains(in, surface) }

// New makes the checks for a workspace.
func New(in Input) (*Checker, error) {
	c := &Checker{secrets: map[string][]string{}}
	cfg := in.Config
	team := cfg.Tracker.Team
	seen := map[string]bool{}
	for _, k := range in.Keys {
		seen[k] = true
	}
	keys := slices.Sorted(maps.Keys(seen))
	everywhere := func(expr, what string) {
		c.hard = append(c.hard, pattern{what: what, re: regexp.MustCompile(`(?:^|[^A-Za-z0-9])(` + expr + `)`), group: 1},
			// Branches are in lowercase.
			pattern{what: what, re: regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(` + expr + `)`), group: 1, in: []string{Branch}})
	}
	if team != "" {
		everywhere(regexp.QuoteMeta(team)+`-[0-9]+`, "a key of an issue")
	}
	if len(keys) > 0 {
		var quoted []string
		for _, k := range keys {
			quoted = append(quoted, regexp.QuoteMeta(k))
		}
		// The longest first, since the first that matches counts.
		slices.SortFunc(quoted, func(a, b string) int { return len(b) - len(a) })
		everywhere(`(?:`+strings.Join(quoted, "|")+`)\b`, "a key of an issue")
	}
	c.hard = append(c.hard, pattern{what: "the address of the tracker", re: regexp.MustCompile(`(?i)\blinear\.app/[^\s)>\]"']*`)})

	var others []string
	for _, t := range in.Teams {
		if t != team {
			others = append(others, regexp.QuoteMeta(t))
		}
	}
	if len(others) > 0 {
		slices.Sort(others)
		c.soft = append(c.soft, pattern{name: "issue-keys", what: "a key of an issue of another team",
			re: regexp.MustCompile(`(?:^|[^A-Za-z0-9])((?:` + strings.Join(others, "|") + `)-[0-9]+)`), group: 1})
	}
	roles := []string{}
	for _, r := range slices.Sorted(maps.Keys(cfg.Roles)) {
		roles = append(roles, regexp.QuoteMeta(r))
	}
	for _, s := range []struct{ name, what, expr string }{
		{"speckit-ids", "an id of a spec or its tasks", `\b(?:T[0-9]{3}|(?:FR|SC)-[0-9]{3}|US[0-9]{1,2})\b`},
		{"flow-paths", "a path of the flow", `\bspecs/[A-Z][A-Z0-9]*-[0-9]+|(?:^|[\s"'` + "`" + `/(=:,])\.specify(?:[/\s"'` + "`" + `),:;]|$)|\bworktrees/[A-Z][A-Z0-9]*-[0-9]+` +
			`|\broles/(?:` + strings.Join(roles, "|") + `)\b`},
		{"flow-words", "a word on the flow", `(?i)\bspec-?kit\b|\bopstruss[- ]flow\b`},
		{"flow-phrases", "a word on the spec or the plan", `(?i)\b(?:per|according to|as (?:described|specified|defined|stated|outlined|written|required) (?:in|by))` +
			` the (?:spec|plan|tasks|task list)(?:\.md)?\b`},
		{"ai-attribution", "a word on an AI as the author", `(?i)^\s*co-authored-by:.*\b(?:claude|codex|copilot|gemini|cursor|anthropic|openai|chatgpt|gpt)\b` +
			`|\b(?:generated|written|created|made|produced) (?:with|by|using) \[?(?:claude|codex|copilot|gemini|cursor|chatgpt|gpt|an? (?:ai|llm))\b|🤖 ?generated`},
	} {
		if s.name == "flow-paths" && len(roles) == 0 {
			continue
		}
		c.soft = append(c.soft, pattern{name: s.name, what: s.what, re: regexp.MustCompile(s.expr)})
	}

	for i, d := range cfg.Publish.Deny {
		re, err := regexp.Compile(d.Pattern)
		if err != nil {
			return nil, fmt.Errorf("publish.deny[%d]: %w", i, err)
		}
		c.deny = append(c.deny, pattern{what: "what publish.deny names", re: re, in: d.In})
	}
	for _, a := range cfg.Publish.Allow {
		e := allowed{text: a.Text, builtin: a.Builtin, in: a.In}
		if a.Path != "" {
			e.path = Glob(a.Path)
		}
		c.allow = append(c.allow, e)
	}
	for _, name := range slices.Sorted(maps.Keys(in.Secrets)) {
		if forms := secretForms(in.Secrets[name]); len(forms) > 0 {
			c.secrets[name] = forms
		}
	}
	for _, p := range cfg.Protect {
		c.protect = append(c.protect, Glob(p))
		c.globs = append(c.globs, p)
	}
	return c, nil
}

// secretLeast is the length of the shortest secret that is looked for: a
// shorter one is in too many texts.
const secretLeast = 8

// secretForms are the forms in which the value of a secret can be in a
// text: as it is, each line of a long one, and in base64, at each of the
// three places that it can have in the text that was encoded.
func secretForms(value string) []string {
	var forms []string
	value = strings.TrimSpace(value)
	parts := []string{value}
	if strings.Contains(value, "\n") {
		parts = nil
		for _, l := range strings.Split(value, "\n") {
			// The frame of a key is no secret.
			if l = strings.TrimSpace(l); len(l) >= 24 && !strings.HasPrefix(l, "-----") {
				parts = append(parts, l)
			}
		}
	}
	for _, p := range parts {
		if len(p) < secretLeast {
			continue
		}
		forms = append(forms, p)
		for offset := range 3 {
			raw := append(make([]byte, offset), p...)
			for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
				e := enc.EncodeToString(raw)
				// What also depends on the text before and after is cut off.
				first := []int{0, 2, 3}[offset]
				last := len(raw) * 8 / 6
				if last-first >= secretLeast {
					forms = append(forms, e[first:last])
				}
			}
		}
	}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// Text checks a text on a surface. where names the text, and a line of one
// that has several comes after it. Lines that are in skip are those of a
// template, which no agent wrote.
func (c *Checker) Text(surface, where, text string, skip map[string]bool) []Found {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var found []Found
	for i, l := range lines {
		if skip[strings.TrimSpace(l)] {
			continue
		}
		at := where
		if len(lines) > 1 {
			at = fmt.Sprintf("%s, line %d", where, i+1)
		}
		found = append(found, c.line(surface, at, "", l)...)
	}
	return found
}

// line checks one line, of the file with the path, or of no file for "".
func (c *Checker) line(surface, where, file, line string) []Found {
	var found []Found
	for _, name := range slices.Sorted(maps.Keys(c.secrets)) {
		for _, form := range c.secrets[name] {
			if strings.Contains(line, form) {
				found = append(found, Found{Where: where, What: "the value of the secret " + name})
				break
			}
		}
	}
	told := map[string]bool{}
	add := func(p pattern, match string) {
		what := fmt.Sprintf("%s, %q", p.what, strings.TrimSpace(match))
		if p.name != "" {
			what += " (" + p.name + ")"
		}
		if !told[what] {
			told[what] = true
			found = append(found, Found{Where: where, What: what})
		}
	}
	for _, p := range slices.Concat(c.hard, c.deny) {
		if !on(p.in, surface) {
			continue
		}
		for _, m := range p.re.FindAllStringSubmatchIndex(line, -1) {
			add(p, line[m[2*p.group]:m[2*p.group+1]])
		}
	}
	for _, p := range c.soft {
		for _, m := range p.re.FindAllStringSubmatchIndex(line, -1) {
			from, to := m[2*p.group], m[2*p.group+1]
			if !c.excepted(p.name, surface, file, line, from, to) {
				add(p, line[from:to])
			}
		}
	}
	return found
}

// excepted reports whether publish.allow excepts a match of a soft pattern.
func (c *Checker) excepted(name, surface, file, line string, from, to int) bool {
	for _, a := range c.allow {
		switch {
		case !on(a.in, surface):
		case a.builtin != "":
			if a.builtin == name {
				return true
			}
		case a.path != nil:
			if surface == Code && file != "" && a.path.MatchString(file) {
				return true
			}
		case a.text != "":
			for i := 0; ; {
				j := strings.Index(line[i:], a.text)
				if j < 0 {
					break
				}
				if j += i; from >= j && to <= j+len(a.text) {
					return true
				}
				i = j + 1
			}
		}
	}
	return false
}

// File is a file that a change adds, changes, moves, or removes.
type File struct {
	Path string
	// New is true for a file that has the path since the change.
	New bool
	// Lines are the lines that the change adds, by their numbers.
	Lines []Line
}

// Line is a line of a file.
type Line struct {
	N    int
	Text string
}

// Files checks the files of a change of a repository: what it adds to each,
// and the paths that are new. Lines that are in moved were there before.
func (c *Checker) Files(repo string, files []File, moved map[string]bool) []Found {
	var found []Found
	for _, f := range files {
		where := path.Join(repo, f.Path)
		if f.New {
			found = append(found, c.line(Code, "the path "+where, f.Path, f.Path)...)
		}
		for _, l := range f.Lines {
			if text := strings.TrimSpace(l.Text); text != "" && !moved[text] {
				found = append(found, c.line(Code, fmt.Sprintf("%s:%d", where, l.N), f.Path, l.Text)...)
			}
		}
	}
	return found
}

// agentFolders are the folders of agents and of their specs, and agentFiles
// their files, which stay out of a repository at any depth.
var (
	agentFolders = []string{".specify", ".claude", ".codex", ".agents"}
	agentFiles   = []string{"CLAUDE.md", "AGENTS.md"}
	specsFolder  = regexp.MustCompile(`(?:^|/)specs/[A-Z][A-Z0-9]*-[0-9]+(?:/|$)`)
)

// Paths checks the paths of a change of a repository, whatever it does to
// them: those of agents and specs, and those that protect names.
func (c *Checker) Paths(repo string, files []File) []Found {
	var found []Found
	for _, f := range files {
		where := path.Join(repo, f.Path)
		parts := strings.Split(f.Path, "/")
		name := parts[len(parts)-1]
		agents := slices.Contains(agentFiles, name) || specsFolder.MatchString(f.Path)
		for _, dir := range parts[:len(parts)-1] {
			agents = agents || slices.Contains(agentFolders, dir)
		}
		// A file or a link with the name of such a folder is no better.
		agents = agents || slices.Contains(agentFolders, name)
		if agents {
			found = append(found, Found{Where: where, What: "a file of agents, which no change adds or touches"})
			continue
		}
		for i, p := range c.protect {
			if p.MatchString(f.Path) {
				found = append(found, Found{Where: where, What: fmt.Sprintf("a path that protect names, %q", c.globs[i])})
				break
			}
		}
	}
	return found
}

// issueKeys matches what looks like a key of an issue.
var issueKeys = regexp.MustCompile(`(?:^|[^A-Za-z0-9])([A-Z][A-Z0-9]*)-([0-9]+)`)

// KeysIn gives the keys of issues of the teams that a text names. What only
// looks like one, as UTF-8, is of no team.
func KeysIn(text string, teams []string) []string {
	var keys []string
	for _, m := range issueKeys.FindAllStringSubmatch(text, -1) {
		if slices.Contains(teams, m[1]) {
			keys = append(keys, m[1]+"-"+m[2])
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}
