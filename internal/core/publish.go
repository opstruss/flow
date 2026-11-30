package core

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/opstruss/flow/internal/config"
)

// Publication is what a stage publishes of a repository: its work, as one
// commit on the branch of the issue.
type Publication struct {
	Branch string `json:"branch"`
	Base   string `json:"base"`
	// Last is the commit that the flow pushed last, or "".
	Last string `json:"last"`
	// Parent is the commit that the work is on top of, and Tree are the files
	// with it, or "" when the stage changed nothing there.
	Parent string `json:"parent"`
	Tree   string `json:"tree"`
	// With is the commit of the base that the work takes in, after a
	// conflict with it, or "".
	With string `json:"with"`
	// Flat makes one commit of the branch, on top of With, in place of those
	// that are there.
	Flat    bool   `json:"flat"`
	Message string `json:"message"`
	// Title and Body are those of the pull request, unless there is one.
	Title string `json:"title"`
	Body  string `json:"body"`
}

// typeOf is the type of an issue, or the default one for "".
func typeOf(cfg *config.Config, typ string) *config.Type {
	if typ == "" {
		typ = cfg.Defaults.Type
	}
	if t := cfg.Types[typ]; t != nil {
		return t
	}
	return &config.Type{}
}

// Prefix is the prefix of the branches and commits of a type of issue, or
// of the default one for "".
func Prefix(cfg *config.Config, typ string) string { return typeOf(cfg, typ).Prefix }

var nameVariable = regexp.MustCompile(`\{\{\s*(prefix|slug)\s*\}\}`)

// BranchName is the name of the branch of an issue in a repository.
func BranchName(cfg *config.Config, repo, prefix, slug string) string {
	name := cfg.Git.Branch
	if r := cfg.Repos[repo]; r != nil && r.Git.Branch != "" {
		name = r.Git.Branch
	}
	return nameVariable.ReplaceAllStringFunc(name, func(m string) string {
		if strings.Contains(m, "slug") {
			return slug
		}
		return prefix
	})
}

// FreeSlug is the slug, or the slug with the least number after it, that is
// not taken.
func FreeSlug(slug string, taken func(slug string) bool) string {
	for n := 1; ; n++ {
		s := slug
		if n > 1 {
			s = fmt.Sprintf("%s-%d", slug, n)
		}
		if !taken(s) {
			return s
		}
	}
}

// Subject is the first line of a commit, and the title of its pull request,
// from what the agent proposes: a whole line for a repository with a
// pattern of its own.
func Subject(cfg *config.Config, repo, prefix, subject string) string {
	subject = strings.TrimSpace(subject)
	if r := cfg.Repos[repo]; r != nil && r.Git.SubjectPattern != "" || prefix == "" {
		return subject
	}
	return prefix + ": " + subject
}

// SubjectProblem says why what the agent proposes cannot be the first line of
// a commit, or "".
func SubjectProblem(cfg *config.Config, repo, prefix, subject string) string {
	line := Subject(cfg, repo, prefix, subject)
	if r := cfg.Repos[repo]; r != nil && r.Git.SubjectPattern != "" {
		if re, err := regexp.Compile(r.Git.SubjectPattern); err == nil && !re.MatchString(line) {
			return fmt.Sprintf("%q does not match %s", line, r.Git.SubjectPattern)
		}
		return ""
	}
	most := cfg.Git.SubjectMax
	own := strings.ToLower(strings.TrimSpace(subject))
	switch n := len([]rune(line)); {
	case prefix != "" && (strings.HasPrefix(own, prefix+":") || strings.HasPrefix(own, prefix+"(")):
		return fmt.Sprintf("%q begins with the prefix, which the flow adds", strings.TrimSpace(subject))
	case n > most:
		return fmt.Sprintf("%q has %d characters, and %d is the most", line, n, most)
	}
	return ""
}
