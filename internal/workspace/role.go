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
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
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
	// Typed is true for an issue that has a type.
	Typed bool `json:"typed"`
	// Given are the documents that the role was given, by their paths.
	Given []string `json:"given"`
	// Guard is what the stage must leave as it is.
	Guard guard `json:"guard"`
}

func (r Role) keptFile() string {
	return filepath.Join(r.OwnDir(r.Issue), "roles", r.Stage.Role+".json")
}

// The folders of specs/<issue>/ of the workspace that no role gets.
const (
	briefsDir = "briefs"
	notesDir  = "notes"
)

// Documents are what the documents of a role are made of.
type Documents struct {
	Issue core.Full
	Board []core.BoardIssue
	// Since is when the issue stopped before a person set run on again, or
	// the zero time: the comments after it answer the stop.
	Since time.Time
}

// Prepare makes the folder of the role ready for a stage: what the role
// gets, and nothing else of the issue, and the skills and settings of its
// agent. A new attempt starts without the result of the one before; an
// attempt that goes on keeps what it wrote.
func (r Role) Prepare(d Documents) error {
	var k kept
	if err := readJSON(r.keptFile(), &k); err != nil {
		return err
	}
	again := k.Stage == r.Stage.Name && k.Attempt == r.Attempt
	root, err := openRoot(r.Dir())
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if !again {
		if err := remove(root, path.Join(r.docs(), core.ResultFile)); err != nil {
			return err
		}
	}
	k = kept{Stage: r.Stage.Name, Attempt: r.Attempt, Typed: d.Issue.Type != ""}
	if k.Given, err = r.give(root, d, again); err != nil {
		return err
	}
	if err := r.writeAgentFiles(root); err != nil {
		return err
	}
	if k.Guard, err = r.guard(); err != nil {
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
// got before and does not get now. A stage that plans gets the documents
// of the plan before, to change them.
func (r Role) give(root *os.Root, d Documents, again bool) ([]string, error) {
	given := map[string][]byte{}
	for _, doc := range r.role().Gets {
		switch doc {
		case "issue":
			given["issue.md"] = issueDoc(d.Issue)
		case "comments":
			given["comments.md"] = commentsDoc(d.Issue, d.Since)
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
	for _, name := range []string{"issue.md", "comments.md", "board.md", "spec.md", "plan.md", "tasks.md"} {
		if _, ok := given[name]; !ok && !r.plans() {
			if err := remove(root, path.Join(r.docs(), name)); err != nil {
				return nil, err
			}
		}
	}
	names := slices.Sorted(maps.Keys(given))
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
	return names, root.MkdirAll(r.docs(), 0o755)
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

// writeAgentFiles writes what the agent of the role reads of its folder:
// spec-kit and its skills, from the workspace, and its settings.
func (r Role) writeAgentFiles(root *os.Root) error {
	for _, dir := range []string{".specify", ".claude", "context"} {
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
	for _, dir := range []string{".claude/skills", ".claude/commands"} {
		if _, err := copyTree(ws, dir, root, dir, nil); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Config.Repos)) {
		file := "context/" + name + ".md"
		if err := copyFile(ws, file, root, file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	feature, err := json.Marshal(map[string]string{"feature_directory": r.docs()})
	if err != nil {
		return err
	}
	if err := writeFile(root, ".specify/feature.json", append(feature, '\n'), 0o644); err != nil {
		return err
	}
	settings, err := r.settings()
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
func (r Role) settings() (map[string]any, error) {
	abs := func(path string) string { return "/" + path + "/**" }
	repos := filepath.Join(r.IssueDir(r.Issue), "repos")
	allow := []string{
		// A worker says with it that it is done.
		"Bash(orca orchestration:*)",
		"Edit(specs/**)", "Write(specs/**)",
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
				allow = append(allow, "Bash("+strings.Join(argv, " ")+")")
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
	var k kept
	if err := readJSON(r.keptFile(), &k); err != nil {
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
		return rel == core.ResultFile || rel == briefsDir || rel == notesDir || slices.Contains(k.Given, rel) ||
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

// Typed reports whether the issue had a type when the stage began.
func (r Role) Typed() (bool, error) {
	var k kept
	err := readJSON(r.keptFile(), &k)
	return k.Typed, err
}

// Result reads the file of the result of the stage, or gives fs.ErrNotExist
// for a stage that wrote none.
func (r Role) Result() ([]byte, error) {
	root, err := openRoot(r.Dir())
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return readFile(root, path.Join(r.docs(), core.ResultFile))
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

// commentsDoc is comments.md: what people said, without the comments of
// the flow.
func commentsDoc(is core.Full, since time.Time) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Comments on %s\n", is.Key)
	n := 0
	for _, c := range is.Comments {
		if core.OwnComment(is.Key, c.ID) {
			continue
		}
		n++
		fmt.Fprintf(&b, "\n## %s, %s", cmp.Or(oneLine(c.Author), "someone"), c.At.UTC().Format("2006-01-02 15:04 UTC"))
		if !since.IsZero() && c.At.After(since) {
			b.WriteString(", new since the issue stopped")
		}
		fmt.Fprintf(&b, "\n\n%s\n", strings.TrimSpace(c.Body))
	}
	if n == 0 {
		b.WriteString("\nNo comments.\n")
	}
	return []byte(b.String())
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
