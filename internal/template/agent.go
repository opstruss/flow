package template

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"
)

//go:embed agent prompts
var agentFS embed.FS

// Brief is what AGENTS.md of a step is made of: the rules of the flow, the
// languages, the facts of the step, and what the workspace adds.
type Brief struct {
	Issue, Stage, Step, Role string
	Attempt                  int
	// Docs is the folder of the documents, in the folder of the role.
	Docs string
	// Write is true for a role that changes code, and Protect are the paths
	// that it must not.
	Write   bool
	Protect []string
	// Result is true for a step that writes the result of the stage, and
	// Example is one.
	Result  bool
	Example string
	// Rejects is true for a stage that can reject.
	Rejects bool
	// Planning is true for a stage that plans, and Types are the types that
	// its issue may get.
	Planning bool
	Types    []string
	Change   *BriefChange
	// Comment is true for a role that may ask for a comment, and Reply for one
	// that may answer threads of findings.
	Comment, Reply bool
	// Reviews are the repositories whose pull requests the role reviews.
	Reviews   []string
	Languages []BriefLanguage
	// Files are what the step must leave in Docs.
	Files     []string
	Slot      int
	Documents []BriefFile
	Repos     []BriefRepo
	// Answers is the document with what people said since the issue
	// stopped, and Earlier the one that says how the step ended before.
	Answers, Earlier string
	// Rules are those of the workspace.
	Rules []BriefRules
	// Reads are the files to read before a repository changes.
	Reads []BriefFile
}

// BriefChange is what a step proposes for what is published.
type BriefChange struct {
	SlugMost, SubjectMax int
	// Named is true for an issue whose branch has its name already.
	Named    bool
	Patterns []BriefPattern
	// Pulls and Commits are the documents with the templates of pull requests
	// and commits.
	Pulls, Commits []BriefPattern
}

// BriefPattern is how a repository writes its subjects.
type BriefPattern struct{ Repo, Pattern string }

// BriefLanguage is the language of one kind of writing.
type BriefLanguage struct{ What, Name string }

// BriefFile is a file, with what it is.
type BriefFile struct{ Path, What string }

// BriefRepo is a repository.
type BriefRepo struct {
	Name, Dir, Check, Setup string
	// Base is the branch that changes go to, and Branch that of the issue,
	// or "" for one that it has not.
	Base, Branch string
	// Out is true for one that is not in the scope of the plan.
	Out bool
}

// BriefRules are rules of the workspace: the text, or the file that holds
// it.
type BriefRules struct{ Title, Text, Path string }

// AgentsFile fills AGENTS.md of a step.
func AgentsFile(b Brief) ([]byte, error) { return agentFile("brief.md.tmpl", b) }

// StepPrompt is what the prompt of a step is made of.
type StepPrompt struct {
	Issue, Stage, Step, Docs string
	// Skill is the skill that it runs, with its file, or "".
	Skill, SkillPath string
	Text             string
	Instructions     string
	Result           bool
}

// PromptFile fills the prompt of a step.
func PromptFile(p StepPrompt) ([]byte, error) {
	p.Text, p.Instructions = strings.TrimSpace(p.Text), strings.TrimSpace(p.Instructions)
	return agentFile("step.md.tmpl", p)
}

// FollowUp is what a message to a worker that was kept open is made of.
type FollowUp struct {
	Docs string
	// Paused is true for one whose provider asked to wait; the others asked
	// a person. Answers is the document with what was said since, or "".
	Paused  bool
	Answers string
	Result  bool
}

// FollowUpMessage fills a message to a worker that was kept open.
func FollowUpMessage(f FollowUp) (string, error) {
	b, err := agentFile("follow-up.md.tmpl", f)
	return string(b), err
}

func agentFile(name string, data any) ([]byte, error) {
	b, err := agentFS.ReadFile("agent/" + name)
	if err != nil {
		return nil, err
	}
	t, err := template.New(name).Option("missingkey=error").Parse(string(b))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := t.Execute(&out, data); err != nil {
		return nil, err
	}
	return append(bytes.TrimSpace(out.Bytes()), '\n'), nil
}

var promptName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// HasPrompt reports whether the workspace at root has prompts/<name>.md.
func HasPrompt(root, name string) bool {
	info, err := os.Stat(filepath.Join(root, "prompts", name+".md"))
	return promptName.MatchString(name) && err == nil && info.Mode().IsRegular()
}

// Prompt gives the prompt with the name, for the workspace at root: its
// prompts/<name>.md, or the built-in one. It gives fs.ErrNotExist when there
// is none.
func Prompt(root, name string) (string, error) {
	if !promptName.MatchString(name) {
		return "", fmt.Errorf("%q is not a name of a prompt: lowercase letters, digits, - and _", name)
	}
	b, err := os.ReadFile(filepath.Join(root, "prompts", name+".md"))
	if errors.Is(err, fs.ErrNotExist) {
		b, err = agentFS.ReadFile("prompts/" + name + ".md")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("no prompt %s: write prompts/%s.md; the built-in ones are %s: %w", name, name, strings.Join(Prompts(), ", "), fs.ErrNotExist)
	}
	return string(b), err
}

// Prompts are the names of the built-in prompts, without those that go with
// a skill of the same name.
func Prompts() []string {
	entries, err := agentFS.ReadDir("prompts")
	if err != nil {
		panic(err)
	}
	var names []string
	for _, e := range entries {
		if name := strings.TrimSuffix(e.Name(), ".md"); !strings.HasPrefix(name, "speckit-") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// languages are the names of common languages, by their codes.
var languages = map[string]string{
	"ar": "Arabic", "de": "German", "en": "English", "es": "Spanish", "fr": "French", "hi": "Hindi", "id": "Indonesian",
	"it": "Italian", "ja": "Japanese", "ko": "Korean", "ms": "Malay", "nl": "Dutch", "pl": "Polish", "pt": "Portuguese",
	"ru": "Russian", "th": "Thai", "tr": "Turkish", "uk": "Ukrainian", "vi": "Vietnamese", "zh": "Chinese",
}

// LanguageName writes the code of a language for an agent.
func LanguageName(code string) string {
	base, _, _ := strings.Cut(code, "-")
	switch name := languages[base]; {
	case code == "issue":
		return "the language of the issue"
	case name == "":
		return "the language with the code `" + code + "`"
	default:
		return name + " (`" + code + "`)"
	}
}
