package template

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrompt(t *testing.T) {
	root := t.TempDir()
	got, err := Prompt(root, "plan_review")
	if err != nil || !strings.Contains(got, "Review the plan of the issue") || HasPrompt(root, "plan_review") {
		t.Errorf("got %q, %v", got, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plan_review", "qa"} {
		if err := os.WriteFile(filepath.Join(root, "prompts", name+".md"), []byte("Mine, with {{this}}.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Prompt(root, name); err != nil || got != "Mine, with {{this}}.\n" || !HasPrompt(root, name) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := Prompt(root, "none"); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "no prompt none: write prompts/none.md; the built-in ones are bug, chore, implement, plan_review,") {
		t.Errorf("got %v", err)
	}
	for _, name := range []string{"../secret", "", "A", "x/y"} {
		if _, err := Prompt(root, name); err == nil || !strings.Contains(err.Error(), "is not a name of a prompt") || HasPrompt(root, name) {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range Prompts() {
		if strings.HasPrefix(name, "speckit") {
			t.Errorf("%s goes with a skill", name)
		}
	}
}

func TestPromptFile(t *testing.T) {
	// What a prompt says is not read as a template.
	b, err := PromptFile(StepPrompt{Issue: "ENG-1", Stage: "dev", Step: "implement", Docs: "specs/ENG-1", Text: "\nUse {{.Issue}} and\n\n\n`{{range}}`.\n\n", Result: true})
	want := "# ENG-1 dev: implement\n\n`AGENTS.md` in this folder holds your rules, your documents, and your\nrepositories. Read it first.\n\n" +
		"Use {{.Issue}} and\n\n\n`{{range}}`.\n\nThen write `specs/ENG-1/result.json`, as `AGENTS.md` says, and report that you are\ndone.\n"
	if err != nil || string(b) != want {
		t.Errorf("got %q, %v", b, err)
	}
}

func TestFollowUp(t *testing.T) {
	for want, f := range map[string]FollowUp{
		"The provider of your agent takes requests again.\nRead `AGENTS.md` again, which is new, and go on with your step to its end.\n": {Docs: "specs/ENG-1", Paused: true, Answers: "answers.md"},
		"A person answered you: `specs/ENG-1/answers.md` holds what was said on the issue\nsince you asked.\nRead `AGENTS.md` again, which is new, and go on with your step to its end. `specs/ENG-1/result.json` is gone: write it again at the end.\n": {
			Docs: "specs/ENG-1", Answers: "answers.md", Result: true},
	} {
		if got, err := FollowUpMessage(f); err != nil || got != want {
			t.Errorf("got  %q, %v\nwant %q", got, err, want)
		}
	}
	if got, err := FollowUpMessage(FollowUp{Docs: "specs/ENG-1"}); err != nil || !strings.HasPrefix(got, "A person set the issue going again, and wrote nothing on it.") {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestLanguageName(t *testing.T) {
	for code, want := range map[string]string{"en": "English (`en`)", "pt-BR": "Portuguese (`pt-BR`)", "issue": "the language of the issue", "tlh": "the language with the code `tlh`"} {
		if got := LanguageName(code); got != want {
			t.Errorf("%s: %s", code, got)
		}
	}
}
