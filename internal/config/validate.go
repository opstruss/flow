package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	namePattern     = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	keyPattern      = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	secretPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	envPattern      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	teamPattern     = regexp.MustCompile(`^[A-Z][A-Z0-9]*$`)
	languagePattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	workflowPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	colorPattern    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	refPattern      = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	variablePattern = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
)

// The fixed lists of the file.
var (
	// Gets are the documents that a role can get in its folder.
	Gets = []string{"issue", "comments", "board", "spec", "plan", "tasks", "findings", "diff", "checks", "threads", "conflict"}
	// Documents are the documents of specs/<issue>/ that a stage can
	// require.
	Documents = []string{"spec", "plan", "tasks"}
	// Actions are what a role can ask for in its result.
	Actions = []string{"create_issue", "link", "comment", "review", "reply"}
	// Surfaces are where the publish checks look.
	Surfaces = []string{"branch", "commit", "pr", "review", "code"}
	// SoftPatterns are the named patterns that publish.allow can turn off.
	SoftPatterns = []string{"issue-keys", "speckit-ids", "flow-paths", "flow-words", "flow-phrases", "ai-attribution"}
	// StateTypes are the types of states, in the order that a team keeps.
	StateTypes = []string{"backlog", "unstarted", "started", "completed", "canceled"}
	// Workflows are the built-in workflows, which a type uses as its base.
	Workflows = []string{"feature", "bug"}
	// ComponentTasks are the tasks of the component, which a workflow of
	// the workspace cannot be named after.
	ComponentTasks = []string{"dispatch", "begin", "builtin", "finish", "step", "check", "tasks-left", "git"}
)

// The settings blocks that hold an identity, which are allowed in defaults
// and profiles also when no stage reads their agent.
var identityBlocks = map[string]string{"author": "dev", "reviewer": "review", "merger": "merge"}

type checker struct {
	c    *Config
	errs Errors
}

func (k *checker) add(path, format string, args ...any) {
	k.errs = append(k.errs, &Error{Path: path, Msg: fmt.Sprintf(format, args...)})
}

// Validate checks the file against the rules that each part of OpsTruss
// Flow relies on, beyond the types of its keys.
func (c *Config) Validate() Errors {
	k := &checker{c: c}
	k.flow()
	k.language()
	k.tracker()
	k.runner()
	k.repos()
	k.limits()
	k.git()
	k.publish()
	k.protect()
	k.roles()
	k.states()
	k.stages()
	k.agents()
	k.identities()
	k.types()
	k.settings()
	k.labels()
	return k.errs
}

// placeholder reports whether text still holds an example of init, as
// <owner>.
func placeholder(s string) bool {
	i := strings.IndexByte(s, '<')
	return i >= 0 && strings.IndexByte(s[i:], '>') > 0
}

func quoteList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func (k *checker) flow() {
	f := k.c.Flow
	switch {
	case !namePattern.MatchString(f.Label):
		k.add("/flow/label", "%q is not a name of a label group: lowercase letters, digits, - and _", f.Label)
	case f.Label == "type" || f.Label == "profile":
		k.add("/flow/label", "%q is the label group of issue %ss", f.Label, f.Label)
	}
	if w := f.WorkDir; w != "" && !strings.HasPrefix(w, "/") && !strings.HasPrefix(w, "~/") {
		k.add("/flow/work_dir", "must be an absolute path, or start with ~/, outside the workspace")
	}
}

func (k *checker) language() {
	l := k.c.Language
	check := func(key, v string, issue bool) {
		switch {
		case v == "" && key != "default":
		case v == "issue" && issue:
		case v == "issue":
			k.add("/language/"+key, "issue is only for tracker and documents")
		case !languagePattern.MatchString(v):
			k.add("/language/"+key, "%q is not a language code, as en or id", v)
		}
	}
	check("default", l.Default, false)
	check("tracker", l.Tracker, true)
	check("documents", l.Documents, true)
	check("review", l.Review, false)
	check("repo", l.Repo, false)
}

func (k *checker) tracker() {
	t := k.c.Tracker
	switch t.Kind {
	case "linear":
	case "":
		k.add("/tracker/kind", "missing; write kind: linear")
	default:
		k.add("/tracker/kind", "%q is not a tracker that this version knows; it knows linear", t.Kind)
	}
	switch {
	case placeholder(t.Team):
		k.add("/tracker/team", "%s is the example that init wrote; write the key of the team, as ENG, or give init --team", t.Team)
	case t.Team == "":
		k.add("/tracker/team", "missing; write the key of the team, as ENG")
	case !teamPattern.MatchString(t.Team):
		k.add("/tracker/team", "%q is not the key of a team: uppercase letters and digits, as ENG", t.Team)
	}
	for _, f := range []struct{ key, v string }{{"identity", t.Identity}, {"setup_identity", t.SetupIdentity}} {
		if f.v == "" {
			continue
		}
		id, ok := k.c.Identities[f.v]
		switch {
		case !ok:
			k.add("/tracker/"+f.key, "no identity %q; identities are: %s", f.v, quoteList(sortedKeys(k.c.Identities)))
		case id.Kind != "linear" && id.Kind != "linear-app":
			k.add("/tracker/"+f.key, "the identity %q is of kind %s; the tracker takes linear or linear-app", f.v, id.Kind)
		}
	}
}

func (k *checker) runner() {
	switch r := k.c.Runner; r.Kind {
	case "orca":
	case "":
		k.add("/runner/kind", "missing; write kind: orca")
	default:
		k.add("/runner/kind", "%q is not a runner that this version knows; it knows orca", r.Kind)
	}
}

// argv checks a program written as a list.
func (k *checker) argv(path string, argv []string) {
	for i, a := range argv {
		if a == "" {
			k.add(path+pointer(i), "an empty argument")
		}
	}
	if len(argv) > 0 && strings.ContainsAny(argv[0], " \t") {
		k.add(path, "a program and its arguments, one item each, as [make, test]; a script goes in [sh, -c, '…']")
	}
}

// relative checks a path that must stay inside its repository.
func (k *checker) relative(path, p string) {
	if p == "" || strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") {
		k.add(path, "must be a path inside the repository, without .. or a leading /")
	}
}

func (k *checker) repos() {
	if len(k.c.Repos) == 0 {
		k.add("/repos", "at least one repository, as repos: {app: {url: https://github.com/acme/app.git}}")
		return
	}
	seen := map[string]string{}
	for _, name := range sortedKeys(k.c.Repos) {
		r := k.c.Repos[name]
		base := pointer("repos", name)
		if !namePattern.MatchString(name) {
			k.add(base, "%q is not a name of a folder: lowercase letters, digits, - and _", name)
		}
		switch {
		case placeholder(r.URL):
			k.add(base+"/url", "%s is the example that init wrote; write the URL of the repository, or give init --repo %s=<url>", r.URL, name)
		case r.URL == "":
			k.add(base+"/url", "missing; write the URL of the repository, as https://github.com/acme/app.git")
		default:
			owner, repo, err := ParseRepoURL(r.URL)
			if err != nil {
				k.add(base+"/url", "%v", err)
			} else if other, dup := seen[owner+"/"+repo]; dup {
				k.add(base+"/url", "the same repository as repos.%s", other)
			} else {
				seen[owner+"/"+repo] = name
			}
		}
		if r.Base != "" && !validRef(r.Base) {
			k.add(base+"/base", "%q is not a name of a branch", r.Base)
		}
		if r.Path != "" && strings.TrimSpace(r.Path) == "" {
			k.add(base+"/path", "must be the path of a clone")
		}
		k.argv(base+"/setup", r.Setup)
		k.argv(base+"/check", r.Check)
		k.argv(base+"/check_commit", r.CheckCommit)
		for i, f := range r.SetupFiles {
			k.relative(pointer("repos", name, "setup_files", i), f)
		}
		if r.PRTemplate != "" {
			k.relative(base+"/pr_template", r.PRTemplate)
		}
		switch r.Merge {
		case "", "squash", "merge", "rebase":
		default:
			k.add(base+"/merge", "%q is not a way to merge; write squash, merge, or rebase", r.Merge)
		}
		for i, a := range r.After {
			switch _, ok := k.c.Repos[a]; {
			case a == name:
				k.add(pointer("repos", name, "after", i), "a repository cannot come after itself")
			case !ok:
				k.add(pointer("repos", name, "after", i), "no repository %q; repositories are: %s", a, quoteList(sortedKeys(k.c.Repos)))
			}
		}
		if r.Git.Branch != "" {
			k.branch(base+"/git/branch", r.Git.Branch)
		}
		if p := r.Git.SubjectPattern; p != "" {
			if _, err := regexp.Compile(p); err != nil {
				k.add(base+"/git/subject_pattern", "not a regular expression: %v", err)
			}
		}
	}
	if cycle := afterCycle(k.c.Repos); cycle != "" {
		k.add("/repos", "after goes in a circle: %s", cycle)
	}
}

// afterCycle finds a circle in the after of the repositories.
func afterCycle(repos map[string]*Repo) string {
	state := map[string]int{} // 1 while visited, 2 when done
	var path []string
	var visit func(string) string
	visit = func(n string) string {
		switch state[n] {
		case 1:
			i := slices.Index(path, n)
			return strings.Join(append(slices.Clone(path[i:]), n), " → ")
		case 2:
			return ""
		}
		state[n] = 1
		path = append(path, n)
		if r, ok := repos[n]; ok {
			for _, a := range r.After {
				if a == n {
					continue
				}
				if c := visit(a); c != "" {
					return c
				}
			}
		}
		path = path[:len(path)-1]
		state[n] = 2
		return ""
	}
	for _, n := range sortedKeys(repos) {
		if c := visit(n); c != "" {
			return c
		}
	}
	return ""
}

// validRef reports whether s can be the name of a branch.
func validRef(s string) bool {
	return refPattern.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "//") &&
		!strings.HasPrefix(s, "/") && !strings.HasSuffix(s, "/") && !strings.HasSuffix(s, ".") &&
		!strings.HasPrefix(s, "-") && !strings.HasSuffix(s, ".lock")
}

// ParseRepoURL reads the owner and the name of a repository on GitHub from
// its URL, over HTTPS or SSH.
func ParseRepoURL(url string) (owner, name string, err error) {
	var rest string
	switch {
	case strings.HasPrefix(url, "https://github.com/"):
		rest = strings.TrimPrefix(url, "https://github.com/")
	case strings.HasPrefix(url, "git@github.com:"):
		rest = strings.TrimPrefix(url, "git@github.com:")
	case strings.HasPrefix(url, "ssh://git@github.com/"):
		rest = strings.TrimPrefix(url, "ssh://git@github.com/")
	default:
		return "", "", fmt.Errorf("%q is not a repository on GitHub, as https://github.com/acme/app.git", url)
	}
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || !ownerPattern.MatchString(parts[0]) || !repoPattern.MatchString(parts[1]) {
		return "", "", fmt.Errorf("%q is not a repository on GitHub, as https://github.com/acme/app.git", url)
	}
	return parts[0], parts[1], nil
}

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)
	repoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// stepTimeoutMost is the longest step that the component waits for.
const stepTimeoutMost = 24 * time.Hour

func (k *checker) limits() {
	l := k.c.Limits
	for _, f := range []struct {
		key      string
		v, least int
	}{
		{"active_issues", l.ActiveIssues, 1},
		{"review_rounds", l.ReviewRounds, 1},
		{"resumes", l.Resumes, 0},
		{"spawn_depth", l.SpawnDepth, 0},
		{"publish_fixes", l.PublishFixes, 0},
	} {
		if f.v < f.least {
			k.add("/limits/"+f.key, "must be %d or more", f.least)
		}
	}
	if l.StepTimeout > Duration(stepTimeoutMost) {
		k.add("/limits/step_timeout", "must be %s or less", strings.TrimSuffix(stepTimeoutMost.String(), "0m0s"))
	}
	if l.StageTokens > l.IssueTokens {
		k.add("/limits/stage_tokens", "more than issue_tokens, which bounds every stage too")
	}
}

// branch checks a template of the name of a branch.
func (k *checker) branch(path, tmpl string) {
	slug := false
	for _, m := range variablePattern.FindAllStringSubmatch(tmpl, -1) {
		switch strings.TrimSpace(m[1]) {
		case "slug":
			slug = true
		case "prefix":
		default:
			k.add(path, "{{%s}} is not a variable of the name of a branch; it takes {{prefix}} and {{slug}}", m[1])
			return
		}
	}
	if !slug {
		k.add(path, "must hold {{slug}}, so that each issue has a branch of its own")
		return
	}
	if !validRef(variablePattern.ReplaceAllString(tmpl, "x")) {
		k.add(path, "%q does not make a name of a branch", tmpl)
	}
}

func (k *checker) git() {
	k.branch("/git/branch", k.c.Git.Branch)
	if m := k.c.Git.SubjectMax; m < 20 || m > 200 {
		k.add("/git/subject_max", "must be from 20 to 200")
	}
}

func (k *checker) surfaces(path string, in []string) {
	for i, s := range in {
		if !slices.Contains(Surfaces, s) {
			k.add(path+pointer(i), "%q is not a surface; surfaces are: %s", s, quoteList(Surfaces))
		}
	}
}

func (k *checker) publish() {
	for i, d := range k.c.Publish.Deny {
		base := pointer("publish", "deny", i)
		if d.Pattern == "" {
			k.add(base, "missing pattern")
		} else if _, err := regexp.Compile(d.Pattern); err != nil {
			k.add(base+"/pattern", "not a regular expression: %v", err)
		}
		k.surfaces(base+"/in", d.In)
	}
	for i, a := range k.c.Publish.Allow {
		base := pointer("publish", "allow", i)
		n := 0
		for _, v := range []string{a.Text, a.Path, a.Builtin} {
			if v != "" {
				n++
			}
		}
		if n != 1 {
			k.add(base, "exactly one of text, path, and builtin")
		}
		if a.Builtin != "" && !slices.Contains(SoftPatterns, a.Builtin) {
			k.add(base+"/builtin", "%q is not a pattern that allow can turn off; they are: %s", a.Builtin, quoteList(SoftPatterns))
		}
		if a.Path != "" {
			k.relative(base+"/path", a.Path)
		}
		k.surfaces(base+"/in", a.In)
	}
}

func (k *checker) protect() {
	for i, p := range k.c.Protect {
		if p == "" || strings.HasPrefix(p, "/") {
			k.add(pointer("protect", i), "must be a path or a glob inside the repository, as .github/workflows/**")
		}
	}
}

func (k *checker) roles() {
	if len(k.c.Roles) == 0 {
		k.add("/roles", "at least one role")
	}
	for _, name := range sortedKeys(k.c.Roles) {
		r := k.c.Roles[name]
		base := pointer("roles", name)
		if !namePattern.MatchString(name) {
			k.add(base, "%q is not a name of a role: lowercase letters, digits, - and _", name)
		}
		switch r.Code {
		case "read", "write":
		case "":
			k.add(base+"/code", "missing; write code: read or code: write")
		default:
			k.add(base+"/code", "%q is neither read nor write", r.Code)
		}
		seen := map[string]bool{}
		for i, g := range r.Gets {
			switch {
			case !slices.Contains(Gets, g):
				k.add(pointer("roles", name, "gets", i), "%q is not a document that a role gets; they are: %s", g, quoteList(Gets))
			case seen[g]:
				k.add(pointer("roles", name, "gets", i), "%s twice", g)
			}
			seen[g] = true
		}
		for _, a := range sortedKeys(r.Can) {
			act := r.Can[a]
			p := pointer("roles", name, "can", a)
			if !slices.Contains(Actions, a) {
				k.add(p, "%q is not an action; actions are: %s", a, quoteList(Actions))
				continue
			}
			if act == nil {
				continue
			}
			switch {
			case a == "create_issue" && act.Max < 1:
				k.add(p+"/max", "how many issues a stage may make, at least 1")
			case a != "create_issue" && act.Max != 0:
				k.add(p+"/max", "only create_issue takes max")
			}
			if a != "create_issue" && act.Flow {
				k.add(p+"/flow", "only create_issue takes flow")
			}
		}
	}
}

func (k *checker) states() {
	if len(k.c.States) == 0 {
		k.add("/states", "at least one state")
		return
	}
	keys := map[string]bool{}
	names := map[string]bool{}
	rank := 0
	for i, s := range k.c.States {
		base := pointer("states", i)
		switch {
		case !keyPattern.MatchString(s.Key):
			k.add(base+"/key", "%q is not a key: lowercase letters, digits, and _", s.Key)
		case keys[s.Key]:
			k.add(base+"/key", "%s twice", s.Key)
		}
		keys[s.Key] = true
		switch n := strings.ToLower(strings.TrimSpace(s.Name)); {
		case n == "":
			k.add(base+"/name", "missing; the name of the state in the tracker")
		case names[n]:
			k.add(base+"/name", "%q twice", s.Name)
		default:
			names[n] = true
		}
		r := slices.Index(StateTypes, s.Type)
		switch {
		case s.Type == "triage" || s.Type == "duplicate":
			k.add(base+"/type", "a state of type %s cannot be made; types are: %s", s.Type, quoteList(StateTypes))
		case r < 0:
			k.add(base+"/type", "%q is not a type of state; types are: %s", s.Type, quoteList(StateTypes))
		case r < rank:
			k.add(base+"/type", "a %s state after a %s one; the tracker keeps the types in the order %s", s.Type, StateTypes[rank], quoteList(StateTypes))
		default:
			rank = r
		}
		if s.Color != "" && !colorPattern.MatchString(s.Color) {
			k.add(base+"/color", "%q is not a color, as \"#e2e2e2\"; quote it, since # starts a comment", s.Color)
		}
	}
}

// state returns the state with the key, or nil.
func (c *Config) state(key string) *State {
	for _, s := range c.States {
		if s.Key == key {
			return s
		}
	}
	return nil
}

func (k *checker) stateRef(path, key string, open bool) {
	s := k.c.state(key)
	if s == nil {
		keys := make([]string, len(k.c.States))
		for i, s := range k.c.States {
			keys[i] = s.Key
		}
		k.add(path, "no state %q; states are: %s", key, quoteList(keys))
		return
	}
	if open && (s.Type == "completed" || s.Type == "canceled") {
		k.add(path, "the state %s is %s, which no stage takes issues from", key, s.Type)
	}
}

func (k *checker) workflowName(path, name string) {
	switch {
	case !workflowPattern.MatchString(name):
		k.add(path, "%q is not a name of a workflow: lowercase letters, digits, and -", name)
	case slices.Contains(ComponentTasks, name):
		k.add(path, "%q is a task of the component; name the workflow otherwise", name)
	}
}

func (k *checker) stages() {
	if len(k.c.Stages) == 0 {
		k.add("/stages", "at least one stage")
		return
	}
	names := map[string]bool{}
	queues := map[string]string{}
	working := map[string]string{}
	for _, s := range k.c.Stages {
		names[s.Name] = true
		if s.Queue != "" {
			if _, dup := queues[s.Queue]; !dup {
				queues[s.Queue] = s.Name
			}
		}
		if s.Working != "" {
			if _, dup := working[s.Working]; !dup {
				working[s.Working] = s.Name
			}
		}
	}
	seen := map[string]bool{}
	for i, s := range k.c.Stages {
		base := pointer("stages", i)
		switch {
		case !keyPattern.MatchString(s.Name):
			k.add(base+"/name", "%q is not a name of a stage: lowercase letters, digits, and _", s.Name)
		case seen[s.Name]:
			k.add(base+"/name", "%s twice", s.Name)
		}
		seen[s.Name] = true
		switch s.Kind {
		case "", "merge":
		default:
			k.add(base+"/kind", "%q is not a kind of stage; the only kind is merge", s.Kind)
		}
		if s.Queue == "" {
			k.add(base+"/queue", "missing; the state that the stage takes issues from")
		} else {
			k.stateRef(base+"/queue", s.Queue, true)
			if other := queues[s.Queue]; other != s.Name {
				k.add(base+"/queue", "the queue of the stage %s too", other)
			}
			if other, ok := working[s.Queue]; ok {
				k.add(base+"/queue", "the working state of the stage %s", other)
			}
		}
		if s.Working != "" {
			k.stateRef(base+"/working", s.Working, true)
			if s.Working == s.Queue {
				k.add(base+"/working", "the same state as queue")
			}
		}
		if s.Role == "" {
			k.add(base+"/role", "missing; the role that works on the stage")
		} else if _, ok := k.c.Roles[s.Role]; !ok {
			k.add(base+"/role", "no role %q; roles are: %s", s.Role, quoteList(sortedKeys(k.c.Roles)))
		}
		if s.Settings != "" && !names[s.Settings] {
			k.add(base+"/settings", "no stage %q to read the settings of", s.Settings)
		}
		if s.Pass == "" {
			k.add(base+"/pass", "missing; the state that the stage moves an issue to when it passes")
		} else {
			k.stateRef(base+"/pass", s.Pass, false)
		}
		if s.Fail != "" {
			k.stateRef(base+"/fail", s.Fail, false)
		}
		switch {
		case s.Kind == "merge" && s.Conflict == "":
			k.add(base+"/conflict", "missing; the state that a merge moves an issue to after it resolves a conflict")
		case s.Kind == "merge":
			k.stateRef(base+"/conflict", s.Conflict, false)
		case s.Conflict != "":
			k.add(base+"/conflict", "only a stage of kind merge takes conflict")
		}
		role := k.c.Roles[s.Role]
		for j, d := range s.Requires {
			switch {
			case !slices.Contains(Documents, d):
				k.add(pointer("stages", i, "requires", j), "%q is not a document of specs/<issue>/; they are: %s", d, quoteList(Documents))
			case role != nil && !slices.Contains(role.Gets, d):
				k.add(pointer("stages", i, "requires", j), "the role %s does not get %s", s.Role, d)
			}
		}
		switch {
		case len(s.Requires) > 0 && s.Otherwise == "":
			k.add(base+"/otherwise", "missing; the state that an issue goes to when it lacks what requires names")
		case len(s.Requires) > 0:
			k.stateRef(base+"/otherwise", s.Otherwise, false)
		case s.Otherwise != "":
			k.add(base+"/otherwise", "only a stage with requires takes otherwise")
		}
		if g := s.Gate; g != nil {
			if _, ok := k.c.Roles[g.Role]; !ok {
				k.add(base+"/gate/role", "no role %q; roles are: %s", g.Role, quoteList(sortedKeys(k.c.Roles)))
			}
			if g.Workflow == "" {
				k.add(base+"/gate/workflow", "missing; the workflow of the gate")
			} else {
				k.workflowName(base+"/gate/workflow", g.Workflow)
			}
		}
	}
}

func (k *checker) agents() {
	if len(k.c.Agents) == 0 {
		k.add("/agents", "at least one agent")
	}
	for _, name := range sortedKeys(k.c.Agents) {
		a := k.c.Agents[name]
		base := pointer("agents", name)
		if !namePattern.MatchString(name) {
			k.add(base, "%q is not a name of an agent: lowercase letters, digits, - and _", name)
		}
		switch a.Kind {
		case "claude", "codex":
		case "":
			k.add(base+"/kind", "missing; claude or codex")
		default:
			k.add(base+"/kind", "%q is not an agent that the runner knows; it knows claude and codex", a.Kind)
		}
		for _, f := range []struct {
			key, v string
			list   []string
		}{{"model", a.Model, a.Models}, {"effort", a.Effort, a.Efforts}} {
			plural := f.key + "s"
			if len(f.list) == 0 {
				k.add(base+"/"+plural, "at least one")
			}
			for i, v := range f.list {
				if v == "" || slices.Index(f.list, v) != i {
					k.add(pointer("agents", name, plural, i), "empty, or twice")
				}
			}
			switch {
			case f.v == "":
				k.add(base+"/"+f.key, "missing; the %s that a stage gets when it names none", f.key)
			case len(f.list) > 0 && !slices.Contains(f.list, f.v):
				k.add(base+"/"+f.key, "%q is not in %s", f.v, plural)
			}
		}
		for _, e := range sortedKeys(a.Env) {
			if !envPattern.MatchString(e) {
				k.add(pointer("agents", name, "env", e), "%q is not a name of a variable", e)
			}
			if s := a.Env[e].Secret; a.Env[e].Text == "" && s != "" && !secretPattern.MatchString(s) {
				k.add(pointer("agents", name, "env", e, "secret"), "%q is not a name of a secret", s)
			}
		}
	}
}

func (k *checker) identities() {
	for _, name := range sortedKeys(k.c.Identities) {
		id := k.c.Identities[name]
		base := pointer("identities", name)
		if !namePattern.MatchString(name) {
			k.add(base, "%q is not a name of an identity: lowercase letters, digits, - and _", name)
		}
		switch {
		case id.Secret == "":
			k.add(base+"/secret", "missing; the name of the secret in opstruss.yaml that holds its credential")
		case !secretPattern.MatchString(id.Secret):
			k.add(base+"/secret", "%q is not a name of a secret: lowercase letters, digits, and _", id.Secret)
		}
		app := id.Kind == "github-app"
		switch id.Kind {
		case "github", "github-app", "linear", "linear-app":
		case "":
			k.add(base+"/kind", "missing; github, github-app, linear, or linear-app")
		default:
			k.add(base+"/kind", "%q is not a kind of identity; kinds are: github, github-app, linear, linear-app", id.Kind)
		}
		switch {
		case app && id.AppID <= 0:
			k.add(base+"/app_id", "missing; the id of the GitHub App")
		case !app && id.AppID != 0:
			k.add(base+"/app_id", "only a github-app takes app_id")
		}
		switch {
		case app && id.InstallationID <= 0:
			k.add(base+"/installation_id", "missing; the id of the installation of the GitHub App")
		case !app && id.InstallationID != 0:
			k.add(base+"/installation_id", "only a github-app takes installation_id")
		}
		switch {
		case id.Kind == "linear-app" && id.ClientID == "":
			k.add(base+"/client_id", "missing; the client id of the OAuth app")
		case id.Kind != "linear-app" && id.ClientID != "":
			k.add(base+"/client_id", "only a linear-app takes client_id")
		}
		if g := id.Git; g != nil {
			if strings.HasPrefix(id.Kind, "linear") {
				k.add(base+"/git", "an identity of the tracker makes no commits")
			}
			if strings.TrimSpace(g.Name) == "" {
				k.add(base+"/git/name", "missing; the name of the author of commits")
			}
			if !strings.Contains(g.Email, "@") {
				k.add(base+"/git/email", "missing, or not an email address")
			}
		}
	}
}

func (k *checker) types() {
	if len(k.c.Types) == 0 {
		k.add("/types", "at least one type of issue, as types: {feature: {prefix: feat}}")
	}
	names := map[string]bool{}
	for _, s := range k.c.Stages {
		names[s.Name] = true
	}
	for _, name := range sortedKeys(k.c.Types) {
		t := k.c.Types[name]
		base := pointer("types", name)
		if !namePattern.MatchString(name) {
			k.add(base, "%q is not a name of a type: lowercase letters, digits, - and _", name)
		}
		if !workflowPattern.MatchString(t.Prefix) {
			k.add(base+"/prefix", "missing, or not lowercase letters, digits, and -, as feat")
		}
		if t.Base != "" && !slices.Contains(Workflows, t.Base) {
			k.add(base+"/base", "%q is not a built-in workflow; they are: %s", t.Base, quoteList(Workflows))
		}
		if t.Requires != nil {
			for i, d := range *t.Requires {
				if !slices.Contains(Documents, d) {
					k.add(pointer("types", name, "requires", i), "%q is not a document of specs/<issue>/; they are: %s", d, quoteList(Documents))
				}
			}
		}
		for _, st := range sortedKeys(t.Workflows) {
			p := pointer("types", name, "workflows", st)
			if !names[st] {
				k.add(p, "no stage %q", st)
			}
			k.workflowName(p, t.Workflows[st])
		}
	}
	if d := k.c.Defaults.Type; d != "" {
		if _, ok := k.c.Types[d]; !ok {
			k.add("/defaults/type", "no type %q; types are: %s", d, quoteList(sortedKeys(k.c.Types)))
		}
	}
}

// labels checks that each name of a label is there once: a tracker may take
// a name once, whatever groups its labels are in.
func (k *checker) labels() {
	taken := map[string]string{"type": "the label group of issue types", "profile": "the label group of issue profiles",
		"run": "a label of the group " + k.c.Flow.Label, "stopped": "a label of the group " + k.c.Flow.Label}
	take := func(path, name, what string) {
		if other, dup := taken[name]; dup {
			k.add(path, "%q is %s too, and a tracker takes the name of a label once", name, other)
			return
		}
		taken[name] = what
	}
	if l := k.c.Flow.Label; l != "type" && l != "profile" {
		take("/flow/label", l, "the label group of the flow")
	}
	for _, name := range sortedKeys(k.c.Types) {
		take(pointer("types", name), name, "a type")
	}
	for _, name := range sortedKeys(k.c.Profiles) {
		take(pointer("profiles", name), name, "a profile")
	}
}

// settings checks defaults and profiles: each block names settings that a
// stage reads, and every stage resolves, for each profile, to an agent with
// that model and effort, with a reviewer who is not the author.
func (k *checker) settings() {
	read := map[string]bool{}
	for _, s := range k.c.Stages {
		read[s.SettingsName()] = true
	}
	blocks := func(prefix string, set map[string]*Settings) {
		for _, b := range sortedKeys(set) {
			p := prefix + pointer(b)
			holdsID := b == "dev" || b == "review" || b == "merge"
			if !read[b] && !holdsID {
				k.add(p, "no stage reads the settings %q; stages read: %s", b, quoteList(sortedKeys(read)))
				continue
			}
			s := set[b]
			if s == nil {
				continue
			}
			for _, f := range []struct{ key, v string }{{"author", s.Author}, {"reviewer", s.Reviewer}, {"merger", s.Merger}} {
				if f.v == "" {
					continue
				}
				if want := identityBlocks[f.key]; b != want {
					k.add(p+"/"+f.key, "%s is read from %s.%s only", f.key, want, f.key)
					continue
				}
				k.forgeIdentity(p+"/"+f.key, f.v)
			}
			if s.Agent != "" {
				if _, ok := k.c.Agents[s.Agent]; !ok {
					k.add(p+"/agent", "no agent %q; agents are: %s", s.Agent, quoteList(sortedKeys(k.c.Agents)))
				}
			}
		}
	}
	blocks("/defaults", k.c.Defaults.Settings)
	for _, name := range sortedKeys(k.c.Profiles) {
		if !namePattern.MatchString(name) {
			k.add(pointer("profiles", name), "%q is not a name of a profile: lowercase letters, digits, - and _", name)
		}
		blocks(pointer("profiles", name), k.c.Profiles[name])
	}
	// Each stage, without a profile and with each.
	need := map[string]string{}
	for _, s := range k.c.Stages {
		role := k.c.Roles[s.Role]
		if role == nil {
			continue
		}
		needs := func(f string) {
			if _, ok := need[f]; !ok {
				need[f] = s.Name
			}
		}
		if role.Code == "write" || role.Can["reply"] != nil {
			needs("author")
		}
		if role.Can["review"] != nil {
			needs("reviewer")
		}
		if s.Kind == "merge" {
			needs("merger")
		}
	}
	// Each block that a stage reads, once, named by the first stage that
	// reads it.
	var order []string
	first := map[string]string{}
	for _, s := range k.c.Stages {
		b := s.SettingsName()
		if _, ok := first[b]; !ok {
			first[b] = s.Name
			order = append(order, b)
		}
	}
	for _, f := range []string{"author", "reviewer", "merger"} {
		if stage, ok := need[f]; ok && k.c.IdentityFor(f, "") == "" {
			k.add(pointer("defaults", identityBlocks[f]), "missing %s: the stage %s needs the identity that %s", f, stage, map[string]string{
				"author": "writes code, commits, pushes, and opens pull requests", "reviewer": "reviews pull requests", "merger": "merges pull requests"}[f])
		}
	}
	// Without a profile, then with each; a profile that leaves a block out
	// resolves it as defaults do, which is checked already.
	for _, prof := range append([]string{""}, sortedKeys(k.c.Profiles)...) {
		where := "defaults"
		if prof != "" {
			where = "profiles." + prof
		}
		writes := func(b string) bool { return prof == "" || k.c.Profiles[prof][b] != nil }
		for _, b := range order {
			if !writes(b) {
				continue
			}
			r, err := k.c.Resolve(b, prof)
			if err != nil {
				p := pointer("defaults", b)
				if prof != "" {
					p = pointer("profiles", prof, b)
				}
				k.add(p, "for the stage %s: %v", first[b], err)
				continue
			}
			a := k.c.Agents[r.Agent]
			if !slices.Contains(a.Models, r.Model) {
				k.add(k.settingPath(prof, b, "model"), "for the stage %s with %s: the agent %s has no model %q; it has: %s", first[b], where, r.Agent, r.Model, quoteList(a.Models))
			}
			if !slices.Contains(a.Efforts, r.Effort) {
				k.add(k.settingPath(prof, b, "effort"), "for the stage %s with %s: the agent %s has no effort %q; it has: %s", first[b], where, r.Agent, r.Effort, quoteList(a.Efforts))
			}
		}
		if !writes("dev") && !writes("review") {
			continue
		}
		author, reviewer := k.c.IdentityFor("author", prof), k.c.IdentityFor("reviewer", prof)
		if author != "" && author == reviewer && k.c.Identities[author] != nil {
			k.add(k.settingPath(prof, "review", "reviewer"), "with %s the reviewer is the author, %s; GitHub does not let an author approve their own pull request", where, author)
		}
	}
}

// settingPath is the path of a setting in a profile, or in defaults when
// the profile does not write it.
func (k *checker) settingPath(prof, block, key string) string {
	if prof != "" {
		if s := k.c.Profiles[prof][block]; s != nil {
			return pointer("profiles", prof, block, key)
		}
	}
	return pointer("defaults", block, key)
}

func (k *checker) forgeIdentity(path, name string) {
	id, ok := k.c.Identities[name]
	switch {
	case !ok:
		k.add(path, "no identity %q; identities are: %s", name, quoteList(sortedKeys(k.c.Identities)))
	case !id.Forge():
		k.add(path, "the identity %q is of kind %s; this takes github or github-app", name, id.Kind)
	}
}
