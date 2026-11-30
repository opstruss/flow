package workspace

import (
	"cmp"
	"context"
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
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/git"
)

// Role is the folder of a role of a stage, for an issue.
type Role struct {
	Dirs
	Config  *config.Config
	Issue   string
	Stage   *config.Stage
	Attempt int
}

// Dir is the folder, which the agent works in.
func (r Role) Dir() string { return r.RoleDir(r.Issue, r.Stage.Role) }

// docs is the folder of the documents, in the folder of the role.
func (r Role) docs() string { return "specs/" + r.Issue }

func (r Role) role() *config.Role { return r.Config.Roles[r.Stage.Role] }

// plans reports whether the stage is the one that makes the documents that
// the stages after it require.
func (r Role) plans() bool { return r.Stage.SettingsName() == "plan" }

// kept is what the flow keeps of the folder of a role, from begin to
// finish.
type kept struct {
	Stage   string `json:"stage"`
	Attempt int    `json:"attempt"`
	// Type is the type of the issue, or "" for one without.
	Type string `json:"type"`
	// Base is the built-in workflow of the type that the issue had as the
	// attempt began, and Planned is true when it had a plan then: the steps
	// of an attempt stay the same.
	Base    string `json:"base"`
	Planned bool   `json:"planned"`
	// Given are the documents that the role was given, by their paths, Pulls
	// the repositories whose pull requests it was given, and Threads the
	// threads of reviews, by their ids, with their repositories.
	Given   []string          `json:"given"`
	Pulls   []string          `json:"pulls,omitempty"`
	Threads map[string]string `json:"threads,omitempty"`
	// Ignored is how much people said whose word does not count.
	Ignored int `json:"ignored,omitzero"`
	// Templates are those of the repositories, which the agent has a copy of.
	Templates map[string]RepoTemplates `json:"templates,omitempty"`
	// Named is true for an issue whose branch has its name already.
	Named bool `json:"named,omitzero"`
	// Decided is how the stage ended without an agent, or nil.
	Decided *Decided `json:"decided,omitempty"`
	// Guard is what the stage must leave as it is.
	Guard guard `json:"guard"`
}

func (r Role) keptFile() string {
	return filepath.Join(r.OwnDir(r.Issue), "roles", r.Stage.Role+".json")
}

// Decided is how the flow ends a stage without an agent.
type Decided struct {
	Verdict string `json:"verdict"`
	Summary string `json:"summary"`
	// Again is true for a pass after which the change is reviewed again.
	Again bool `json:"again,omitzero"`
}

// kept reads what the flow keeps of the folder.
func (r Role) kept() (k kept, err error) {
	err = readJSON(r.keptFile(), &k)
	return k, err
}

// Decide ends the stage without an agent.
func (r Role) Decide(d *Decided) error {
	k, err := r.kept()
	if err != nil {
		return err
	}
	k.Decided = d
	return writeJSON(r.keptFile(), k)
}

// Decided is how the flow ended the stage without an agent, or nil.
func (r Role) Decided() (*Decided, error) {
	k, err := r.kept()
	if err != nil || k.Stage != r.Stage.Name || k.Attempt != r.Attempt {
		return nil, err
	}
	return k.Decided, nil
}

// Pulls are the repositories whose pull requests the role was given.
func (r Role) Pulls() ([]string, error) {
	k, err := r.kept()
	return k.Pulls, err
}

// Ignored says how much of what people said the role was not given, or is
// "" for nothing.
func (r Role) Ignored() string {
	k, err := r.kept()
	if err != nil || k.Ignored == 0 {
		return ""
	}
	return fmt.Sprint(k.Ignored)
}

// Given is what the result of the stage is checked against.
func (r Role) Given() (core.Given, error) {
	k, err := r.kept()
	return core.Given{Typed: k.Type != "", Named: k.Named, Pulls: k.Pulls, Threads: k.Threads}, err
}

// The folders of specs/<issue>/ of the workspace that no role gets.
const (
	briefsDir = "briefs"
	notesDir  = "notes"
)

// The documents that the flow makes for a role besides what it gets.
const (
	// answersFile holds what people said since the issue stopped.
	answersFile = "answers.md"
	// earlierFile says how a step that goes on ended before.
	earlierFile = "earlier.md"
)

// Documents are what the documents of a role are made of.
type Documents struct {
	Issue core.Full
	Board []core.BoardIssue
	// Since is when the issue stopped before a person set run on again, or
	// the zero time: the comments after it answer the stop.
	Since time.Time
	// Told are the comments of the flow that a planner needs, by their ids.
	Told map[string]core.Told
	// More are documents that the role gets besides, by their paths, as those
	// of the forge, with the repositories and the threads that they tell of.
	More    map[string][]byte
	Pulls   []string
	Threads map[string]string
	// Ignored is how much people said whose word does not count.
	Ignored int
	// Templates are those of the repositories, for a role that publishes.
	Templates map[string]RepoTemplates
	// Named is true for an issue whose branch has its name already.
	Named bool
	// Decided is how the stage ended before an agent began, or nil.
	Decided *Decided
}

// Prepare makes the folder of the role ready for a stage: what the role
// gets, and nothing else of the issue, and the skills and settings of its
// agent. A new attempt starts without what the one before left; an attempt
// that goes on keeps what it wrote.
func (r Role) Prepare(d Documents) error {
	old, err := r.kept()
	if err != nil {
		return err
	}
	again := old.Stage == r.Stage.Name && old.Attempt == r.Attempt
	root, err := openRoot(r.Dir())
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	k := kept{Stage: r.Stage.Name, Attempt: r.Attempt, Type: d.Issue.Type, Pulls: d.Pulls, Threads: d.Threads,
		Ignored: d.Ignored, Templates: d.Templates, Named: d.Named, Decided: d.Decided}
	var before *guard
	if again {
		k.Base, k.Planned, before = old.Base, old.Planned, &old.Guard
	} else {
		k.Base, k.Planned = core.Base(r.Config, k.Type), core.Documents(r.Root, r.Issue)["spec"]
		if err := root.RemoveAll(r.docs()); err != nil {
			return err
		}
	}
	// What a skill keeps in it stays for the steps of the attempt.
	if info, err := root.Lstat(".specify"); !again || err == nil && !info.IsDir() {
		if err := root.RemoveAll(".specify"); err != nil {
			return err
		}
	}
	if k.Given, err = r.give(root, d, again, old.Given); err != nil {
		return err
	}
	if err := r.writeProjectFiles(root); err != nil {
		return err
	}
	if err := r.writeAgentFiles(root); err != nil {
		return err
	}
	if k.Guard, err = r.guard(before); err != nil {
		return err
	}
	return writeJSON(r.keptFile(), k)
}

// remove removes a file that may not be there.
func remove(root *os.Root, name string) error {
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// give writes the documents that the role gets, and removes those that it
// got before in the attempt and does not get now. A stage that plans gets
// the documents of the plan before, to change them.
func (r Role) give(root *os.Root, d Documents, again bool, before []string) ([]string, error) {
	given := map[string][]byte{}
	for _, doc := range r.role().Gets {
		switch doc {
		case "issue":
			given["issue.md"] = issueDoc(d.Issue)
		case "comments":
			given["comments.md"] = commentsDoc(d)
		case "board":
			given["board.md"] = boardDoc(r.Issue, d.Board)
		case "spec", "plan", "tasks":
			b, err := os.ReadFile(filepath.Join(r.SpecsDir(r.Issue), doc+".md"))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			given[doc+".md"] = b
		}
	}
	maps.Copy(given, d.More)
	for name, t := range d.Templates {
		if t.Pull != "" {
			given[PullTemplateDoc(name)] = []byte(t.Pull)
		}
		if t.Commit != "" {
			given[CommitTemplateDoc(name)] = []byte(t.Commit)
		}
	}
	if b := answersDoc(d); b != nil {
		given[answersFile] = b
	}
	names := slices.Sorted(maps.Keys(given))
	var parts []string
	if given["plan.md"] != nil && !r.plans() {
		var err error
		if parts, err = r.givePlan(root); err != nil {
			return nil, err
		}
	}
	for _, name := range before {
		// A planner makes documents of the same names.
		if !again || given[name] != nil || slices.Contains(parts, name) || r.plans() && name != answersFile {
			continue
		}
		if err := remove(root, path.Join(r.docs(), name)); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		to := path.Join(r.docs(), name)
		if again && name == "tasks.md" {
			// The agent marks its tasks there.
			if _, err := root.Lstat(to); err == nil {
				continue
			}
		}
		if err := writeFile(root, to, given[name], 0o644); err != nil {
			return nil, err
		}
	}
	if r.plans() && !again {
		if err := r.giveSpecs(root, given); err != nil {
			return nil, err
		}
	}
	return append(names, parts...), root.MkdirAll(r.docs(), 0o755)
}

// givePlan gives what belongs to the plan besides plan.md, as data-model.md
// and contracts/, which the plan and the tasks name.
func (r Role) givePlan(root *os.Root) ([]string, error) {
	specs, err := os.OpenRoot(r.SpecsDir(r.Issue))
	if err != nil {
		return nil, err
	}
	defer func() { _ = specs.Close() }()
	return copyTree(specs, ".", root, r.docs(), func(rel string) bool {
		return slices.Contains([]string{briefsDir, notesDir, "checklists", "spec.md", "plan.md", "tasks.md", core.ResultFile}, rel)
	})
}

// giveSpecs gives the official documents of the issue, when it has some,
// besides those that are given already.
func (r Role) giveSpecs(root *os.Root, given map[string][]byte) error {
	specs, err := os.OpenRoot(r.SpecsDir(r.Issue))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = specs.Close() }()
	_, err = copyTree(specs, ".", root, r.docs(), func(rel string) bool {
		return rel == briefsDir || rel == notesDir || given[rel] != nil
	})
	return err
}

// writeProjectFiles writes what the agent of the role reads of its folder
// besides its documents: spec-kit, and what people know of each repository,
// from the workspace.
func (r Role) writeProjectFiles(root *os.Root) error {
	for _, dir := range []string{"context", "rules"} {
		if err := root.RemoveAll(dir); err != nil {
			return err
		}
	}
	ws, err := os.OpenRoot(r.Root)
	if err != nil {
		return err
	}
	defer func() { _ = ws.Close() }()
	if _, err := copyTree(ws, ".specify", root, ".specify", func(rel string) bool { return rel == "feature.json" }); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		file := contextFile(name)
		if err := copyFile(ws, file, root, file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	feature, err := json.Marshal(map[string]string{"feature_directory": r.docs()})
	if err != nil {
		return err
	}
	return writeFile(root, featureFile, append(feature, '\n'), 0o644)
}

// featureFile names the folder of the documents for spec-kit.
const featureFile = ".specify/feature.json"

func contextFile(repo string) string { return "context/" + repo + ".md" }

// agentDirs are the folders with the skills and settings of agents, which
// the flow writes, and no agent changes.
var agentDirs = []string{".claude", ".agents"}

// writeAgentFiles writes the skills and settings of the agent, anew.
func (r Role) writeAgentFiles(root *os.Root) error {
	for _, dir := range agentDirs {
		if err := root.RemoveAll(dir); err != nil {
			return err
		}
	}
	ws, err := os.OpenRoot(r.Root)
	if err != nil {
		return err
	}
	defer func() { _ = ws.Close() }()
	for _, dir := range []string{".claude/skills", ".claude/commands", ".agents/skills"} {
		if _, err := copyTree(ws, dir, root, dir, nil); err != nil {
			return err
		}
	}
	settings, err := r.settings(root)
	if err != nil {
		return err
	}
	b, err := json.Marshal(settings, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	return writeFile(root, ".claude/settings.json", append(b, '\n'), 0o644)
}

// settings are the settings of Claude Code in the folder of the role: what
// it does without a question, and what it may not do.
func (r Role) settings(root *os.Root) (map[string]any, error) {
	abs := func(path string) string { return "/" + path + "/**" }
	repos := filepath.Join(r.IssueDir(r.Issue), "repos")
	allow := []string{
		// A worker says with it that it is done.
		"Bash(orca orchestration:*)",
		"Edit(specs/**)", "Write(specs/**)",
		// The skill that makes a spec writes it, as it is.
		"Edit(" + featureFile + ")", "Write(" + featureFile + ")",
	}
	skills, err := fs.Glob(root.FS(), ".claude/skills/*/SKILL.md")
	if err != nil {
		return nil, err
	}
	for _, file := range skills {
		name := path.Base(path.Dir(file))
		allow = append(allow, "Skill("+name+")", "Skill("+name+" *)")
	}
	scripts, err := fs.Glob(root.FS(), ".specify/scripts/bash/*.sh")
	if err != nil {
		return nil, err
	}
	for _, file := range scripts {
		for _, at := range []string{file, filepath.Join(r.Dir(), file)} {
			allow = append(allow, "Bash("+at+":*)", "Bash(bash "+at+":*)")
		}
	}
	deny := []string{"Bash(git push:*)", "Bash(gh:*)"}
	for _, kind := range []string{"Read", "Edit"} {
		// The workspace holds the file of the flow and the specs of every
		// issue.
		deny = append(deny, kind+"("+abs(r.Root)+")", kind+"("+abs(r.OwnDir(r.Issue))+")", kind+"("+abs(filepath.Join(r.Work, "coordinator"))+")")
	}
	var dirs []string
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		dir := r.RepoDir(r.Issue, name)
		dirs = append(dirs, dir)
		repo := r.Config.Repos[name]
		for _, argv := range [][]string{repo.Setup, repo.Check} {
			if len(argv) > 0 {
				allow = append(allow, "Bash("+commandLine(argv)+")")
			}
		}
		for _, sub := range []string{"status", "diff", "log", "show", "blame"} {
			allow = append(allow, "Bash(git -C "+dir+" "+sub+":*)")
		}
	}
	for _, sub := range []string{"status", "diff", "log", "show", "blame"} {
		allow = append(allow, "Bash(git "+sub+":*)")
	}
	if r.role().Code == "write" {
		allow = append(allow, "Edit("+abs(repos)+")", "Write("+abs(repos)+")")
	} else {
		deny = append(deny, "Edit("+abs(repos)+")", "Write("+abs(repos)+")")
	}
	others, err := r.others()
	if err != nil {
		return nil, err
	}
	for _, dir := range others {
		deny = append(deny, "Read("+abs(dir)+")", "Edit("+abs(dir)+")")
	}
	slices.Sort(allow)
	slices.Sort(deny)
	return map[string]any{"permissions": map[string]any{
		"additionalDirectories": dirs,
		"allow":                 slices.Compact(allow),
		"deny":                  slices.Compact(deny),
	}}, nil
}

var plainArgument = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// commandLine writes a program and its arguments as a shell takes them.
func commandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if parts[i] = a; !plainArgument.MatchString(a) {
			parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}

// others are the folders of other roles of the issue, and of other issues.
func (r Role) others() ([]string, error) {
	var out []string
	for name := range r.Config.Roles {
		if name != r.Stage.Role {
			out = append(out, r.RoleDir(r.Issue, name))
		}
	}
	entries, err := os.ReadDir(filepath.Join(r.Work, "worktrees"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != r.Issue {
			out = append(out, r.IssueDir(e.Name()))
		}
	}
	slices.Sort(out)
	return out, nil
}

// Collect takes what the stage wrote into the official record of the
// issue, in the workspace: the documents of a plan, the marks in tasks.md
// of a role that writes code, and the notes of the others.
func (r Role) Collect() ([]string, error) {
	k, err := r.kept()
	if err != nil {
		return nil, err
	}
	root, err := openRoot(r.Dir())
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	specs, err := openRoot(r.SpecsDir(r.Issue))
	if err != nil {
		return nil, err
	}
	defer func() { _ = specs.Close() }()
	to := "."
	if !r.plans() {
		to = path.Join(notesDir, r.Stage.Role)
	}
	copied, err := copyTree(root, r.docs(), specs, to, func(rel string) bool {
		return slices.Contains([]string{core.ResultFile, briefsDir, notesDir, answersFile, earlierFile}, rel) || slices.Contains(k.Given, rel) ||
			strings.HasPrefix(path.Base(rel), ".new-")
	})
	if err != nil {
		return nil, err
	}
	if r.role().Code == "write" && slices.Contains(k.Given, "tasks.md") {
		if err := copyFile(root, path.Join(r.docs(), "tasks.md"), specs, "tasks.md"); err != nil {
			return nil, err
		}
	}
	return copied, nil
}

// Type is the type that the issue had when the stage began, or "".
func (r Role) Type() (string, error) {
	k, err := r.kept()
	return k.Type, err
}

// Documents are the texts of the documents that the role was given.
func (r Role) Documents() (string, error) {
	k, err := r.kept()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, name := range k.Given {
		// The patches hold the code, and the rest what people say.
		if strings.HasSuffix(name, ".patch") {
			continue
		}
		text, err := r.read(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		b.Write(text)
		b.WriteString("\n")
	}
	return b.String(), nil
}

// RepoTemplates are the templates of a repository that the role was given, or
// "" for those that it does not have.
type RepoTemplates struct {
	Pull, Commit string
}

// Templates are the templates of a repository, as the flow gave them.
func (r Role) Templates(repo string) (t RepoTemplates, err error) {
	k, err := r.kept()
	if err != nil {
		return t, err
	}
	return k.Templates[repo], nil
}

// WorkflowInput is what the built-in workflow of the stage depends on.
func (r Role) WorkflowInput(prompts func(name string) bool) (core.WorkflowInput, error) {
	k, err := r.kept()
	in := core.WorkflowInput{Config: r.Config, Stage: r.Stage, Base: k.Base, Planned: k.Planned, Documents: map[string]bool{}, Prompts: prompts}
	for _, name := range k.Given {
		in.Documents[strings.TrimSuffix(name, ".md")] = true
	}
	return in, err
}

// Result reads the file of the result of the stage, or gives fs.ErrNotExist
// for a stage that wrote none.
func (r Role) Result() ([]byte, error) { return r.read(core.ResultFile) }

// read reads a document in the folder of the role.
func (r Role) read(name string) ([]byte, error) {
	root, err := openRoot(r.Dir())
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return readFile(root, path.Join(r.docs(), name))
}

// Over is the verdict with which the flow, or a step before the last one,
// ended the stage, or "" for a stage that goes on.
func (r Role) Over() string {
	if d, err := r.Decided(); err == nil && d != nil {
		return d.Verdict
	}
	b, err := r.Result()
	var res struct {
		Verdict string `json:"verdict"`
	}
	if err != nil || json.Unmarshal(b, &res) != nil || res.Verdict == core.Pass {
		return ""
	}
	return res.Verdict
}

// Missing are the files, of those given, that are not in the documents of
// the role, or are empty.
func (r Role) Missing(files []string) ([]string, error) {
	var missing []string
	for _, name := range files {
		switch b, err := r.read(name); {
		case errors.Is(err, fs.ErrNotExist) || err == nil && len(b) == 0:
			missing = append(missing, name)
		case err != nil:
			return nil, err
		}
	}
	return missing, nil
}

// TasksLeft counts the tasks of tasks.md that are not done; a role without
// it has none.
func (r Role) TasksLeft() (int, error) {
	b, err := r.read("tasks.md")
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return core.TasksLeft(b), err
}

// Heads are the commits of the worktrees of the issue.
func (r Role) Heads(ctx context.Context) (map[string]string, error) {
	heads := map[string]string{}
	for name := range r.Config.Repos {
		st, err := git.Git{Dir: r.RepoDir(r.Issue, name)}.State(ctx)
		if err != nil {
			return nil, err
		}
		heads[name] = st.Head
	}
	return heads, nil
}

var priorities = []string{"", "urgent", "high", "medium", "low"}

// issueDoc is issue.md: what people ask for.
func issueDoc(is core.Full) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n", is.Key, oneLine(is.Title))
	if is.Type != "" {
		fmt.Fprintf(&b, "- Type: %s\n", is.Type)
	}
	if is.Priority > 0 && is.Priority < len(priorities) {
		fmt.Fprintf(&b, "- Priority: %s\n", priorities[is.Priority])
	}
	if len(is.BlockedBy) > 0 {
		fmt.Fprintf(&b, "- Blocked by: %s\n", strings.Join(is.BlockedBy, ", "))
	}
	fmt.Fprintf(&b, "\n%s\n", cmp.Or(strings.TrimSpace(is.Body), "No description."))
	return []byte(b.String())
}

// comment writes one comment, of who wrote it.
func comment(b *strings.Builder, c core.Comment, who, note string) {
	fmt.Fprintf(b, "\n## %s, %s%s\n\n%s\n", who, c.At.UTC().Format("2006-01-02 15:04 UTC"), note, strings.TrimSpace(c.Body))
}

// commentsDoc is comments.md: what people said, with what the flow told of
// the plan and of its rejections.
func commentsDoc(d Documents) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Comments on %s\n", d.Issue.Key)
	n := 0
	for _, c := range d.Issue.Comments {
		told, ok := d.Told[c.ID]
		switch {
		case ok && told.Rejects:
			comment(&b, c, "OpsTruss Flow", ", rejected by the stage "+told.Stage)
		case ok:
			fmt.Fprintf(&b, "\n## OpsTruss Flow, %s, the plan of the stage %s\n\nAttempt %d of the plan was told here. What comes after it is about that plan.\n",
				c.At.UTC().Format("2006-01-02 15:04 UTC"), told.Stage, told.Attempt)
		case core.OwnComment(d.Issue.Key, c.ID):
			continue
		case !d.Since.IsZero() && c.At.After(d.Since):
			comment(&b, c, cmp.Or(oneLine(c.Author), "someone"), ", new since the issue stopped")
		default:
			comment(&b, c, cmp.Or(oneLine(c.Author), "someone"), "")
		}
		n++
	}
	if n == 0 {
		b.WriteString("\nNo comments.\n")
	}
	return []byte(b.String())
}

// answersDoc is answers.md: what people said since the issue stopped, or
// nil when there is nothing.
func answersDoc(d Documents) []byte {
	var b strings.Builder
	for _, c := range d.Issue.Comments {
		if !d.Since.IsZero() && c.At.After(d.Since) && !core.OwnComment(d.Issue.Key, c.ID) {
			comment(&b, c, cmp.Or(oneLine(c.Author), "someone"), "")
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return []byte("# What people said on " + d.Issue.Key + " since it stopped\n" + b.String())
}

// boardDoc is board.md: the other open issues.
func boardDoc(issue string, board []core.BoardIssue) []byte {
	var b strings.Builder
	b.WriteString("# The other open issues\n\n| Issue | State | Flow | Blocked by | Title |\n|---|---|---|---|---|\n")
	for _, is := range board {
		if is.Key == issue {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", is.Key, cmp.Or(is.State, "-"), is.Flow, cmp.Or(strings.Join(is.BlockedBy, ", "), "-"),
			strings.ReplaceAll(oneLine(is.Title), "|", `\|`))
	}
	return []byte(b.String())
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
