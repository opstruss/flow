package speckit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fake puts a specify in PATH that does as fn, a script, with the arguments.
func fake(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "specify"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func put(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		name, text, _ := strings.Cut(f, "=")
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

const both = integrationFile + `={"version": "1.4.5", "installed_integrations": ["claude", "codex"]}`
const claude = integrationFile + `={"version": "1.4.5", "installed_integrations": ["claude"]}`

func TestPlan(t *testing.T) {
	fake(t, "exit 1")
	all := slices.Concat(shared, skills("claude"), skills("codex"))
	without := func(files ...string) []string {
		return slices.DeleteFunc(slices.Clone(all), func(f string) bool { return slices.Contains(files, f) })
	}
	for _, tt := range []struct {
		name  string
		files []string
		kinds []string
		want  []string
	}{
		{"nothing is there", nil, []string{"claude", "codex"}, []string{"create spec-kit for claude", "create spec-kit for codex"}},
		{"one kind", nil, []string{"codex"}, []string{"create spec-kit for codex"}},
		{"all is there", append(without(), both), []string{"claude", "codex"}, nil},
		{"all is there, as people made it", without(), []string{"claude", "codex"}, nil},
		{"another kind", append(without(skills("codex")...), claude), []string{"claude", "codex"}, []string{"create spec-kit for codex"}},
		{"another kind that no agent is of", append(without(skills("codex")...), claude), []string{"claude"}, nil},
		{"a skill is gone", append(without(".claude/skills/speckit-plan/SKILL.md"), both), []string{"claude", "codex"},
			[]string{"update spec-kit for claude: .claude/skills/speckit-plan/SKILL.md"}},
		{"a script is gone", append(without(shared[0]), both), []string{"claude", "codex"}, []string{"update spec-kit for claude: .specify/scripts/bash/common.sh"}},
		{"a script and a skill are gone", append(without(shared[0], ".agents/skills/speckit-tasks/SKILL.md"), both), []string{"claude", "codex"},
			[]string{"update spec-kit for claude: .specify/scripts/bash/common.sh", "update spec-kit for codex: .agents/skills/speckit-tasks/SKILL.md"}},
	} {
		root := t.TempDir()
		put(t, root, tt.files...)
		steps, err := Project{Root: root}.Plan(tt.kinds)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		var got []string
		for _, s := range steps {
			got = append(got, s.String())
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q", tt.name, got)
		}
	}
	root := t.TempDir()
	put(t, root, ".specify/templates/spec-template.md=ours")
	_, err := Project{Root: root}.Plan([]string{"claude"})
	if err == nil || !strings.Contains(err.Error(), "remove .specify/, or run specify init --here --force --integration claude there, which writes its templates anew") {
		t.Errorf("spec-kit of another version: %v", err)
	}
	put(t, root, integrationFile+"={")
	if _, err := (Project{Root: root}).Plan([]string{"claude"}); err == nil || !strings.Contains(err.Error(), integrationFile+": ") {
		t.Errorf("a file that is none: %v", err)
	}
	if _, err := (Project{Root: root}).Plan([]string{"other"}); err == nil || !strings.Contains(err.Error(), "of the kind other") {
		t.Errorf("another kind of agent: %v", err)
	}
}

func TestRun(t *testing.T) {
	root := t.TempDir()
	fake(t, `echo "$PWD|$*|$INPUT_CREDENTIALS|$OPSTRUSS_RUN|$NO_COLOR"; exit 3`)
	t.Setenv("INPUT_CREDENTIALS", "secret")
	t.Setenv("OPSTRUSS_RUN", "r")
	p := Project{Root: root}
	steps, err := p.Plan([]string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background(), steps[0])
	want := "specify init --here --force --non-interactive --ignore-agent-tools --script sh --integration claude: exit status 3\n" + real +
		"|init --here --force --non-interactive --ignore-agent-tools --script sh --integration claude|||1"
	if err == nil || err.Error() != want {
		t.Errorf("run: %v", err)
	}
	if err := p.Check([]string{"claude"}); err == nil || !strings.Contains(err.Error(), "specify left no .specify/scripts/bash/common.sh, ") {
		t.Errorf("check: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Run(ctx, steps[0]); err != context.Canceled {
		t.Errorf("cancelled: %v", err)
	}
}

// TestLive runs the specify of this machine, which needs no network: with
// FLOW_SPECKIT_LIVE=1.
func TestLive(t *testing.T) {
	if os.Getenv("FLOW_SPECKIT_LIVE") == "" {
		t.Skip("set FLOW_SPECKIT_LIVE=1 to run specify")
	}
	if _, err := exec.LookPath("specify"); err != nil {
		t.Skip(err)
	}
	p := Project{Root: t.TempDir()}
	kinds := []string{"claude", "codex"}
	put(t, p.Root, "AGENTS.md=ours", "CLAUDE.md=@AGENTS.md", ".claude/settings.json={}", ".claude/skills/ours/SKILL.md=ours", "opstruss.yaml=x")
	up := func(want ...string) {
		t.Helper()
		steps, err := p.Plan(kinds)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range steps {
			got = append(got, s.String())
			if err := p.Run(context.Background(), s); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("steps %q, want %q", got, want)
		}
		if err := p.Check(kinds); err != nil {
			t.Error(err)
		}
		if again, err := p.Plan(kinds); err != nil || len(again) > 0 {
			t.Errorf("steps again: %v, %v", again, err)
		}
	}
	is := func(file, want string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(p.Root, file)); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", file, b, err)
		}
	}
	up("create spec-kit for claude", "create spec-kit for codex")
	for f, want := range map[string]string{"AGENTS.md": "ours", "CLAUDE.md": "@AGENTS.md", ".claude/settings.json": "{}", ".claude/skills/ours/SKILL.md": "ours"} {
		is(f, want)
	}
	if v, err := p.Version(); err != nil || v == "" {
		t.Errorf("version %q, %v", v, err)
	}
	// What people change stays.
	put(t, p.Root, ".specify/templates/spec-template.md=ours", ".specify/memory/constitution.md=ours")
	for _, f := range []string{".claude/skills/speckit-plan/SKILL.md", ".specify/scripts/bash/common.sh", ".agents/skills/speckit-tasks/SKILL.md"} {
		if err := os.Remove(filepath.Join(p.Root, f)); err != nil {
			t.Fatal(err)
		}
	}
	up("update spec-kit for claude: .claude/skills/speckit-plan/SKILL.md, .specify/scripts/bash/common.sh", "update spec-kit for codex: .agents/skills/speckit-tasks/SKILL.md")
	is(".specify/templates/spec-template.md", "ours")
	is(".specify/memory/constitution.md", "ours")
	// A skill that a person changed is not written over: specify says so.
	put(t, p.Root, ".claude/skills/speckit-plan/SKILL.md=ours")
	if err := os.Remove(filepath.Join(p.Root, ".claude/skills/speckit-tasks/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	steps, err := p.Plan(kinds)
	if err != nil || len(steps) != 1 {
		t.Fatalf("steps %v, %v", steps, err)
	}
	if err := p.Run(context.Background(), steps[0]); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Errorf("a skill that a person changed: %v", err)
	}
	is(".claude/skills/speckit-plan/SKILL.md", "ours")
}
