package core

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
)

// ResultFile is the file in specs/<issue>/ of the folder of a role in which
// the agent of a stage says how it ended.
const ResultFile = "result.json"

// The verdicts of a stage.
const (
	// Pass moves the issue on.
	Pass = "pass"
	// Fail is a rejection, which moves the issue back.
	Fail = "fail"
	// Wait puts the issue back in its queue until what blocks it is done.
	Wait = "wait"
	// NeedsInput stops the issue with a question for a person.
	NeedsInput = "needs_input"
)

// Result is what the agent of a stage says of it.
type Result struct {
	Verdict string `json:"verdict"`
	// Summary is what the stage did, why it rejects, or the question.
	Summary string   `json:"summary"`
	Actions []Asked  `json:"actions"`
	Change  *Change  `json:"change"`
	Type    string   `json:"issue_type"`
	Scope   []string `json:"scope"`
}

// Change is what the agent proposes for what is published of its work.
type Change struct {
	Slug  string                 `json:"slug,omitempty"`
	Repos map[string]*RepoChange `json:"repos"`
}

// RepoChange is the change of one repository.
type RepoChange struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
	PRBody  string `json:"pr_body,omitempty"`
}

// Asked is an action that the agent asks for. Which fields it has depends
// on its type.
type Asked struct {
	Type string `json:"type"`
	// Body is the text of comment, review, reply, and create_issue.
	Body string `json:"body"`
	// Repo, Comments, and Resolve are of review, and Thread of reply.
	Repo     string         `json:"repo"`
	Comments []ReviewRemark `json:"comments"`
	Resolve  []string       `json:"resolve"`
	Thread   string         `json:"thread"`
	// Key, Title, and Kind are of create_issue.
	Key   string `json:"key"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	// Relation, Issue, and Reason are of link.
	Relation string `json:"relation"`
	Issue    string `json:"issue"`
	Reason   string `json:"reason"`
}

// ReviewRemark is a remark of a review: on a line, on a file, or on the
// whole change when it names neither.
type ReviewRemark struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Side     string `json:"side"`
	Blocking bool   `json:"blocking"`
	Body     string `json:"body"`
}

// Given is what a result is checked against besides the file: what the role
// was given.
type Given struct {
	// Typed is true for an issue that has a type, and Named for one whose
	// branch has its name.
	Typed, Named bool
	// Pulls are the repositories with a pull request that is open, and
	// Threads those of reviews, by their ids, with their repositories.
	Pulls   []string
	Threads map[string]string
}

// ParseResult reads result.json of a stage, and refuses what its role may
// not say: a key or a repository that is not there, or an action that the
// role may not ask for.
func ParseResult(data []byte, cfg *config.Config, st *config.Stage, g Given) (*Result, error) {
	var r Result
	if err := json.Unmarshal(data, &r, json.RejectUnknownMembers(true)); err != nil {
		var se *json.SemanticError
		if errors.As(err, &se) {
			if errors.Is(se.Err, json.ErrUnknownName) {
				return nil, fmt.Errorf("%s: unknown key %s", ResultFile, config.Display(string(se.JSONPointer)))
			}
			return nil, fmt.Errorf("%s: %s is not of its type", ResultFile, config.Display(string(se.JSONPointer)))
		}
		return nil, fmt.Errorf("%s is not JSON: %v", ResultFile, err)
	}
	var errs []string
	add := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
	switch r.Verdict {
	case Pass, Fail, Wait, NeedsInput:
	case "":
		add("verdict is missing")
	default:
		add("verdict %q is none of pass, fail, wait, and needs_input", r.Verdict)
	}
	if r.Verdict != Pass && strings.TrimSpace(r.Summary) == "" {
		add("summary is missing, which says why the verdict is %s", r.Verdict)
	}
	role := cfg.Roles[st.Role]
	planning := st.SettingsName() == "plan"
	if len(r.Scope) > 0 {
		if !planning {
			add("scope is only for the stage that plans")
		}
		for _, name := range r.Scope {
			if cfg.Repos[name] == nil {
				add("scope: no repository %q", name)
			}
		}
	}
	if r.Type != "" {
		switch {
		case !planning:
			add("issue_type is only for the stage that plans")
		case g.Typed:
			add("issue_type: the issue has a type")
		case cfg.Types[r.Type] == nil:
			add("issue_type: no type %q; types are: %s", r.Type, strings.Join(slices.Sorted(maps.Keys(cfg.Types)), ", "))
		}
	}
	if r.Change != nil {
		checkChange(r.Change, cfg, role, g, add)
	}
	asked := map[string]int{}
	for i, a := range r.Actions {
		can, ok := role.Can[a.Type]
		asked[a.Type]++
		where := fmt.Sprintf("actions[%d]", i)
		switch {
		case !slices.Contains(config.Actions, a.Type):
			add("%s: %q is not an action; actions are: %s", where, a.Type, strings.Join(config.Actions, ", "))
		case !ok:
			add("%s: the role %s may not ask for %s", where, st.Role, a.Type)
		case a.Type == "create_issue" && can != nil && asked[a.Type] > can.Max:
			add("%s: more than %d of create_issue", where, can.Max)
		default:
			a.check(where, cfg, g, add)
		}
	}
	if can(role, "review") {
		r.checkReviews(g, add)
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s: %s", ResultFile, strings.Join(errs, "; "))
	}
	return &r, nil
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// SlugMost is the longest slug.
const SlugMost = 50

func checkChange(c *Change, cfg *config.Config, role *config.Role, g Given, add func(string, ...any)) {
	if role.Code != "write" {
		add("change is only for a role that writes code")
	}
	if g.Named && c.Slug == "" {
		// The branch is there.
	} else if !slugPattern.MatchString(c.Slug) || len(c.Slug) > SlugMost {
		add("change.slug %q is not lowercase letters, digits, and -, at most %d of them", c.Slug, SlugMost)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Repos)) {
		rc := c.Repos[name]
		switch {
		case cfg.Repos[name] == nil:
			add("change.repos: no repository %q", name)
		case rc == nil || strings.TrimSpace(rc.Subject) == "":
			add("change.repos.%s: subject is missing", name)
		case strings.ContainsAny(rc.Subject, "\r\n"):
			add("change.repos.%s: subject is more than a line", name)
		}
	}
}

// Blocking reports whether a remark of a review is one that the change must
// not be merged with.
func (a Asked) Blocking() bool {
	return slices.ContainsFunc(a.Comments, func(c ReviewRemark) bool { return c.Blocking })
}

// ReviewOf is the review that the result asks for of the pull request of a
// repository; without one, that of nothing to say.
func (r *Result) ReviewOf(repo string) Asked {
	for _, a := range r.Actions {
		if a.Type == "review" && a.Repo == repo {
			return a
		}
	}
	return Asked{Type: "review", Repo: repo}
}

// checkReviews checks that the reviews say what the verdict says: what
// blocks is in a remark, where who fixes it finds it.
func (r *Result) checkReviews(g Given, add func(string, ...any)) {
	blocking := false
	seen := map[string]bool{}
	for i, a := range r.Actions {
		if a.Type != "review" {
			continue
		}
		if seen[a.Repo] {
			add("actions[%d]: a second review of %s", i, a.Repo)
		}
		seen[a.Repo] = true
		if a.Blocking() {
			blocking = true
			if strings.TrimSpace(a.Body) == "" {
				add("actions[%d]: body is missing, which a review with a blocking remark needs", i)
			}
		}
	}
	switch {
	case r.Verdict == Pass && blocking:
		add("the verdict is pass, and a remark of a review is blocking")
	case r.Verdict == Fail && !blocking && len(g.Pulls) > 0:
		add("the verdict is fail, and no remark of a review is blocking")
	}
}

// check checks the fields of an action that its role may ask for.
func (a Asked) check(where string, cfg *config.Config, g Given, add func(string, ...any)) {
	missing := func(name, v string) {
		if strings.TrimSpace(v) == "" {
			add("%s: %s is missing", where, name)
		}
	}
	switch a.Type {
	case "comment":
		missing("body", a.Body)
	case "reply":
		missing("thread", a.Thread)
		missing("body", a.Body)
		if _, ok := g.Threads[a.Thread]; a.Thread != "" && !ok {
			add("%s: %q is not a thread that the role was given", where, a.Thread)
		}
	case "create_issue":
		missing("key", a.Key)
		missing("title", a.Title)
		missing("body", a.Body)
		if a.Kind != "" && cfg.Types[a.Kind] == nil {
			add("%s: no type %q", where, a.Kind)
		}
	case "link":
		if a.Relation != "blocked_by" && a.Relation != "related" {
			add("%s: relation %q is neither blocked_by nor related", where, a.Relation)
		}
		if !IsIssueKey(a.Issue) {
			add("%s: %q is not the key of an issue", where, a.Issue)
		}
	case "review":
		switch {
		case cfg.Repos[a.Repo] == nil:
			add("%s: no repository %q", where, a.Repo)
		case !slices.Contains(g.Pulls, a.Repo):
			add("%s: %s has no pull request to review", where, a.Repo)
		}
		for i, c := range a.Comments {
			switch {
			case strings.TrimSpace(c.Body) == "":
				add("%s.comments[%d]: body is missing", where, i)
			case c.Line < 0 || c.Line > 0 && c.Path == "":
				add("%s.comments[%d]: line %d is of no file", where, i, c.Line)
			case c.Side != "" && c.Side != "LEFT" && c.Side != "RIGHT":
				add("%s.comments[%d]: side %q is neither LEFT nor RIGHT", where, i, c.Side)
			}
		}
		for _, id := range a.Resolve {
			if g.Threads[id] != a.Repo {
				add("%s: %q is not a thread of %s that the role was given", where, id, a.Repo)
			}
		}
	}
}
