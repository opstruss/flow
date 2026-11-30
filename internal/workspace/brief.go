package workspace

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/template"
)

// Step is a step of an agent, for the folder of its role.
type Step struct {
	ID string
	// Skill is the skill that it runs, or "", and Kind the kind of its agent.
	Skill, Kind string
	// Text is its prompt, or what goes with its skill, and Instructions are
	// those of the workflow.
	Text, Instructions string
	// Files are what it must leave in specs/<issue>/, and Result is true
	// when that is the result of the stage as well.
	Files  []string
	Result bool
	// Scope are the repositories of the plan, or none for all, Bases the
	// branches that their changes go to, and Branches those of the issue,
	// where it has one.
	Scope    []string
	Bases    map[string]string
	Branches map[string]string
	// Before is the work on the step before this time.
	Before []core.StepWork
}

// rulesInline is the most of a file of rules that AGENTS.md holds itself:
// some agents read no more than 32 KiB of it in all.
const rulesInline = 6 << 10

var skillName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// stepFile names what is written of the nth work on a step.
func (r Role) stepFile(id string, n int) string {
	name := fmt.Sprintf("%s-%d-%s", r.Stage.Name, r.Attempt, id)
	if n > 1 {
		name += fmt.Sprintf("-%d", n)
	}
	return name + ".md"
}

// Prompt is the file of the prompt of the nth work on a step.
func (r Role) Prompt(id string, n int) string {
	return filepath.Join(r.OwnDir(r.Issue), "prompts", r.stepFile(id, n))
}

// Answers is the document with what people said since the issue stopped,
// or "" when there is none.
func (r Role) Answers() string {
	if _, err := r.read(answersFile); err != nil {
		return ""
	}
	return answersFile
}

// Begin makes the folder of the role ready for a step: the skills and
// settings of the agent anew, AGENTS.md of the step, with a copy of it in
// the workspace, and its prompt. What the step before left as the result of
// the stage goes.
func (r Role) Begin(s Step) error {
	k, err := r.kept()
	if err != nil {
		return err
	}
	root, err := openRoot(r.Dir())
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := r.writeAgentFiles(root); err != nil {
		return err
	}
	if k.Guard.Agent, err = r.agentDigests(); err != nil {
		return err
	}
	if err := writeJSON(r.keptFile(), k); err != nil {
		return err
	}
	text := template.StepPrompt{Issue: r.Issue, Stage: r.Stage.Name, Step: s.ID, Docs: r.docs(), Skill: s.Skill,
		Text: s.Text, Instructions: s.Instructions, Result: s.Result}
	if s.Skill != "" {
		if text.SkillPath, err = skillFile(root, s.Skill, s.Kind); err != nil {
			return err
		}
	}
	if err := remove(root, path.Join(r.docs(), core.ResultFile)); err != nil {
		return err
	}
	if err := writeEarlier(root, path.Join(r.docs(), earlierFile), s); err != nil {
		return err
	}
	brief, err := r.brief(root, k, s)
	if err != nil {
		return err
	}
	b, err := template.AgentsFile(brief)
	if err != nil {
		return err
	}
	if err := writeFile(root, "AGENTS.md", b, 0o644); err != nil {
		return err
	}
	if err := writeFile(root, "CLAUDE.md", []byte("@AGENTS.md\n"), 0o644); err != nil {
		return err
	}
	specs, err := openRoot(r.SpecsDir(r.Issue))
	if err != nil {
		return err
	}
	defer func() { _ = specs.Close() }()
	if err := writeFile(specs, path.Join(briefsDir, r.stepFile(s.ID, len(s.Before)+1)), b, 0o644); err != nil {
		return err
	}
	if b, err = template.PromptFile(text); err != nil {
		return err
	}
	prompt := r.Prompt(s.ID, len(s.Before)+1)
	if err := os.MkdirAll(filepath.Dir(prompt), 0o755); err != nil {
		return err
	}
	return os.WriteFile(prompt, b, 0o600)
}

// skillFile is the file of a skill in the folder of the role, for a kind of
// agent.
func skillFile(root *os.Root, skill, kind string) (string, error) {
	if !skillName.MatchString(skill) {
		return "", fmt.Errorf("%q is not a name of a skill: lowercase letters, digits, and -", skill)
	}
	dir := ".claude/skills"
	if kind == "codex" {
		dir = ".agents/skills"
	}
	file := path.Join(dir, skill, "SKILL.md")
	if info, err := root.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("the workspace has no skill %s in %s; opstruss up -d sets spec-kit up", skill, dir)
	}
	return file, nil
}

// writeEarlier writes how a step that goes on ended before, which is not in
// AGENTS.md, since it holds what agents and programs said.
func writeEarlier(root *os.Root, file string, s Step) error {
	if len(s.Before) == 0 {
		return remove(root, file)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# How the step %s ended before\n", s.ID)
	for _, w := range s.Before {
		what := map[core.StepStatus]string{core.StepAsked: "asked a person", core.StepFailed: "was not done as it should be"}[w.Status]
		fmt.Fprintf(&b, "\n## %s, %s\n", w.Started.UTC().Format("2006-01-02 15:04 UTC"), cmp.Or(what, "was cut off"))
		if w.Reason != "" {
			fmt.Fprintf(&b, "\n%s\n", w.Reason)
		}
		if len(w.Denied) > 0 {
			fmt.Fprintf(&b, "\nRefused: %s\n", strings.Join(w.Denied, "; "))
		}
	}
	return writeFile(root, file, []byte(b.String()), 0o644)
}

// documentSays says what each document is.
var documentSays = map[string]string{
	"issue.md":    "the issue, as people wrote it",
	"comments.md": "what people said on it, with what stages of the flow rejected, the oldest first",
	"board.md":    "the other open issues",
	"spec.md":     "what the product should do",
	"plan.md":     "how the change is made",
	"tasks.md":    "the tasks of the change, with a mark at each that is done",
	"findings.md": "what people, reviews, and checks found in the change",
	"diff.md":     "the change, with its patches in `diff/`, and what is new in it",
	"checks.md":   "the checks of the pull requests",
	"threads.md":  "the threads that you began on the change, with what was answered",
	"conflict.md": "the files that conflict with what was merged meanwhile",
}

// brief is what AGENTS.md of a step is made of.
func (r Role) brief(root *os.Root, k kept, s Step) (template.Brief, error) {
	role := r.role()
	b := template.Brief{Issue: r.Issue, Stage: r.Stage.Name, Step: s.ID, Role: r.Stage.Role, Attempt: r.Attempt, Docs: r.docs(),
		Write: role.Code == "write", Protect: r.Config.Protect, Result: s.Result, Rejects: r.Stage.Fail != "", Planning: r.plans(), Files: s.Files}
	if s.Result {
		_, b.Comment = role.Can["comment"]
		if _, ok := role.Can["review"]; ok {
			b.Reviews = k.Pulls
		}
		if _, ok := role.Can["reply"]; ok {
			b.Reply = len(k.Threads) > 0
		}
	}
	if b.Planning && k.Type == "" {
		b.Types = slices.Sorted(maps.Keys(r.Config.Types))
	}
	// What a merge publishes says itself.
	if b.Write && s.Result && r.Stage.Kind != "merge" {
		b.Change = r.briefChange(k)
	}
	var err error
	if b.Example, err = example(b); err != nil {
		return b, err
	}
	b.Languages = r.languages()
	if b.Slot, err = r.Slot(r.Issue); err != nil {
		return b, err
	}
	if b.Documents, err = r.documents(root); err != nil {
		return b, err
	}
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		repo := r.Config.Repos[name]
		out := len(s.Scope) > 0 && !slices.Contains(s.Scope, name)
		br := template.BriefRepo{Name: name, Dir: r.RepoDir(r.Issue, name), Base: s.Bases[name], Branch: s.Branches[name], Check: commandLine(repo.Check), Out: out}
		if b.Write && !out {
			br.Setup = commandLine(repo.Setup)
		}
		b.Repos = append(b.Repos, br)
		if _, err := root.Lstat(contextFile(name)); err == nil {
			b.Reads = append(b.Reads, template.BriefFile{Path: contextFile(name), What: "what people here know of " + name})
		}
		for _, file := range []string{"AGENTS.md", "CLAUDE.md", "CONTRIBUTING.md"} {
			if info, err := os.Lstat(filepath.Join(br.Dir, file)); err == nil && info.Mode().IsRegular() {
				b.Reads = append(b.Reads, template.BriefFile{Path: filepath.Join(br.Dir, file), What: "the rules of " + name})
			}
		}
	}
	has := func(name string) bool {
		_, err := root.Lstat(path.Join(r.docs(), name))
		return err == nil
	}
	if has(answersFile) {
		b.Answers = answersFile
	}
	if has(earlierFile) {
		b.Earlier = earlierFile
	}
	for _, f := range []struct{ name, title string }{{"all", "Rules of the workspace"}, {r.Stage.Role, "Rules for the " + r.Stage.Role}} {
		rules, err := r.rules(root, f.name)
		if err != nil {
			return b, err
		}
		if rules != (template.BriefRules{}) {
			rules.Title = f.title
			b.Rules = append(b.Rules, rules)
		}
	}
	return b, nil
}

// rules reads rules/<name>.md of the workspace. Those that are long go in a
// file of their own in the folder of the role.
func (r Role) rules(root *os.Root, name string) (template.BriefRules, error) {
	file := path.Join("rules", name+".md")
	b, err := os.ReadFile(filepath.Join(r.Root, file))
	if errors.Is(err, fs.ErrNotExist) {
		return template.BriefRules{}, nil
	}
	if err != nil || len(b) <= rulesInline {
		return template.BriefRules{Text: strings.TrimSpace(string(b))}, err
	}
	return template.BriefRules{Path: file}, writeFile(root, file, b, 0o644)
}

// documents are the documents that the role was given, or made.
func (r Role) documents(root *os.Root) ([]template.BriefFile, error) {
	var docs []template.BriefFile
	err := fs.WalkDir(root.FS(), r.docs(), func(name string, d fs.DirEntry, err error) error {
		rel := strings.TrimPrefix(strings.TrimPrefix(name, r.docs()), "/")
		switch {
		case err != nil:
			return err
		case d.IsDir() || !d.Type().IsRegular() || slices.Contains([]string{answersFile, earlierFile, core.ResultFile}, rel):
			return nil
		}
		// The patches are of diff.md.
		if strings.HasSuffix(rel, ".patch") && strings.HasPrefix(rel, "diff/") {
			return nil
		}
		docs = append(docs, template.BriefFile{Path: rel, What: cmp.Or(documentSays[rel], r.templateSays(rel), "a document of the issue")})
		return nil
	})
	// Those that the flow knows come first, in the order of their use.
	order := []string{"issue.md", "comments.md", "board.md", "conflict.md", "findings.md", "diff.md", "checks.md", "threads.md", "spec.md", "plan.md", "tasks.md"}
	rank := func(d template.BriefFile) int {
		if i := slices.Index(order, d.Path); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(docs, func(a, b template.BriefFile) int { return cmp.Compare(rank(a), rank(b)) })
	return docs, err
}

// templateSays says what the document with a template of a repository is.
func (r Role) templateSays(rel string) string {
	for name := range r.Config.Repos {
		switch rel {
		case PullTemplateDoc(name):
			return "the template of pull requests of `" + name + "`"
		case CommitTemplateDoc(name):
			return "how commits of `" + name + "` are written"
		}
	}
	return ""
}

// languages are the languages of what the role writes.
func (r Role) languages() []template.BriefLanguage {
	l, role := r.Config.Language, r.role()
	in := func(own string) string { return template.LanguageName(cmp.Or(own, l.Default)) }
	out := []template.BriefLanguage{
		{What: "Documents, as spec, plan, tasks, and notes", Name: in(l.Documents)},
		{What: "`summary`, questions, and comments on the issue", Name: in(l.Tracker)},
	}
	if _, ok := role.Can["review"]; ok {
		out = append(out, template.BriefLanguage{What: "Reviews", Name: in(l.Review)})
	}
	if role.Code == "write" {
		out = append(out, template.BriefLanguage{What: "Code, its comments, tests, docs, and `change`", Name: in(l.Repo)})
	}
	return out
}

// briefChange says what the step may propose for what is published.
func (r Role) briefChange(k kept) *template.BriefChange {
	c := &template.BriefChange{SlugMost: core.SlugMost, SubjectMax: r.Config.Git.SubjectMax, Named: k.Named}
	if prefix := core.Prefix(r.Config, k.Type); prefix != "" {
		// The flow puts "prefix: " before it.
		c.SubjectMax -= len(prefix) + 2
	}
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		if p := r.Config.Repos[name].Git.SubjectPattern; p != "" {
			c.Patterns = append(c.Patterns, template.BriefPattern{Repo: name, Pattern: p})
		}
		if doc := CommitTemplateDoc(name); slices.Contains(k.Given, doc) {
			c.Commits = append(c.Commits, template.BriefPattern{Repo: name, Pattern: doc})
		}
		if doc := PullTemplateDoc(name); slices.Contains(k.Given, doc) {
			c.Pulls = append(c.Pulls, template.BriefPattern{Repo: name, Pattern: doc})
		}
	}
	return c
}

// example is a result of the step that its role may give.
func example(b template.Brief) (string, error) {
	if !b.Result {
		return indented(struct {
			Verdict string `json:"verdict"`
			Summary string `json:"summary"`
		}{core.NeedsInput, "…"})
	}
	e := struct {
		Verdict string       `json:"verdict"`
		Summary string       `json:"summary"`
		Scope   []string     `json:"scope,omitempty"`
		Type    string       `json:"issue_type,omitempty"`
		Change  *core.Change `json:"change,omitempty"`
		Actions []any        `json:"actions,omitempty"`
	}{Verdict: core.Pass, Summary: "…"}
	if b.Planning {
		e.Scope = []string{"…"}
		if len(b.Types) > 0 {
			e.Type = "…"
		}
	}
	switch {
	case b.Change == nil:
	case b.Change.Named:
		e.Change = &core.Change{Repos: map[string]*core.RepoChange{"…": {Subject: "…", Body: "…"}}}
	default:
		e.Change = &core.Change{Slug: "…", Repos: map[string]*core.RepoChange{"…": {Subject: "…", Body: "…", PRBody: "…"}}}
	}
	for _, name := range b.Reviews {
		e.Actions = append(e.Actions, struct {
			Type     string              `json:"type"`
			Repo     string              `json:"repo"`
			Body     string              `json:"body"`
			Comments []core.ReviewRemark `json:"comments"`
			Resolve  []string            `json:"resolve"`
		}{"review", name, "…", []core.ReviewRemark{{Path: "…", Line: 12, Side: "RIGHT", Body: "…"}}, []string{}})
	}
	return indented(e)
}

func indented(v any) (string, error) {
	b, err := json.Marshal(v, json.Deterministic(true), jsontext.WithIndent("  "))
	return string(b), err
}

// Bases are the branches that changes of the repositories go to: their base,
// or the default branch that opstruss up read.
func Bases(cfg *config.Config, branches map[string]string) map[string]string {
	bases := map[string]string{}
	for name, repo := range cfg.Repos {
		bases[name] = cmp.Or(repo.Base, branches[name])
	}
	return bases
}
