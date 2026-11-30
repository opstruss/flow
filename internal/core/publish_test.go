package core

import (
	"slices"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/config"
)

func TestNames(t *testing.T) {
	cfg := fullConfig(t, func(c *config.Config) {
		c.Repos["source"].Git.Branch = "flow/{{ slug }}"
		c.Repos["catalog"].Git.Branch = ""
	})
	if got := Prefix(cfg, "bug") + " " + Prefix(cfg, "") + " " + Prefix(cfg, "gone"); got != "fix feat " {
		t.Errorf("prefixes %q", got)
	}
	if got := BranchName(cfg, "source", "fix", "a-b") + " " + BranchName(cfg, "catalog", "fix", "a-b"); got != "flow/a-b fix/a-b" {
		t.Errorf("branches %q", got)
	}
	used := []string{"a", "a-2"}
	if got := FreeSlug("a", func(s string) bool { return slices.Contains(used, s) }); got != "a-3" {
		t.Errorf("slug %q", got)
	}
	if got := FreeSlug("b", func(s string) bool { return slices.Contains(used, s) }); got != "b" {
		t.Errorf("slug %q", got)
	}
}

func TestSubject(t *testing.T) {
	cfg := fullConfig(t, func(c *config.Config) {
		c.Git.SubjectMax = 30
		c.Repos["source"].Git.SubjectPattern = ""
		c.Repos["catalog"].Git.SubjectPattern = `^[a-z0-9/]+: .+$`
	})
	for _, tt := range []struct{ repo, subject, want, problem string }{
		{"source", " avoid a panic ", "fix: avoid a panic", ""},
		{"source", "avoid a panic on an empty config", "", "and 30 is the most"},
		{"source", "fix: avoid a panic", "", "begins with the prefix"},
		{"source", "Fix(x): avoid", "", "begins with the prefix"},
		{"source", "fixed tests", "fix: fixed tests", ""},
		{"catalog", "net/http: avoid a panic on an empty config of a server", "net/http: avoid a panic on an empty config of a server", ""},
		{"catalog", "Avoid", "", "does not match"},
	} {
		problem := SubjectProblem(cfg, tt.repo, "fix", tt.subject)
		if (problem == "") != (tt.problem == "") || !strings.Contains(problem, tt.problem) {
			t.Errorf("%s %q: %q, want %q", tt.repo, tt.subject, problem, tt.problem)
		}
		if got := Subject(cfg, tt.repo, "fix", tt.subject); problem == "" && got != tt.want {
			t.Errorf("%s %q: %q, want %q", tt.repo, tt.subject, got, tt.want)
		}
	}
}

func TestRecordOfWhatIsPublished(t *testing.T) {
	r := Record{}
	one := r.With("source", Published{Branch: "fix/x", URL: "https://github.com/acme/app/pull/1"})
	two := one.With("catalog", Published{Branch: "fix/x"}).With("app", Published{URL: "https://github.com/acme/a/pull/2"})
	if len(r.Repos) != 0 || len(one.Repos) != 1 || len(two.Repos) != 3 {
		t.Errorf("got %v, %v, %v", r.Repos, one.Repos, two.Repos)
	}
	if got := two.Pulls(); !slices.Equal(got, []string{"https://github.com/acme/a/pull/2", "https://github.com/acme/app/pull/1"}) {
		t.Errorf("pulls %v", got)
	}
}

func TestIdentities(t *testing.T) {
	run := func(edit func(in *Input), state string, rec *Record) Action {
		t.Helper()
		is := issue("ENG-1", state)
		in := input(t, is)
		in.Logins = map[string]string{"coder-bot": "coder[bot]", "first": "one", "second": "two"}
		if rec != nil {
			rec.V, rec.Issue = 1, "ENG-1"
			in.Records["ENG-1"] = *rec
		}
		if edit != nil {
			edit(&in)
		}
		acts := Plan(in)
		if len(acts) != 1 {
			t.Fatalf("actions %v", acts)
		}
		return acts[0]
	}
	if got := run(nil, "inbox", nil).Identities; got != (Identities{}) {
		t.Errorf("a plan acts as %+v", got)
	}
	if got := run(nil, "ready_to_dev", nil).Identities; got != (Identities{Author: "coder-bot"}) {
		t.Errorf("dev acts as %+v", got)
	}
	if got := run(nil, "ready_review", nil).Identities; got != (Identities{Reviewer: "second"}) {
		t.Errorf("a review acts as %+v", got)
	}
	if got := run(nil, "ready_merge", nil).Identities; got != (Identities{Author: "coder-bot", Merger: "first"}) {
		t.Errorf("a merge acts as %+v", got)
	}
	// An issue keeps those that it has.
	kept := &Record{Author: "first", Reviewer: "coder-bot"}
	if got := run(nil, "changes_requested", kept).Identities; got != (Identities{Author: "first"}) {
		t.Errorf("a rework acts as %+v", got)
	}
	if got := run(nil, "ready_review", kept).Identities; got != (Identities{Reviewer: "coder-bot"}) {
		t.Errorf("another review acts as %+v", got)
	}
	for _, tt := range []struct {
		rec  *Record
		edit func(in *Input)
		want string
	}{
		{&Record{Author: "second"}, nil, "the identity second wrote the code of the issue, and cannot review it"},
		{nil, func(in *Input) { in.Logins["second"] = "Coder[bot]" }, "the identities coder-bot and second are both the account coder[bot]"},
		{&Record{Reviewer: "gone"}, nil, "the identity gone of the issue is not in identities any more"},
	} {
		if got := run(tt.edit, "ready_review", tt.rec); got.Kind != Stop || !strings.Contains(got.Reason, tt.want) {
			t.Errorf("got %v, want %s", got, tt.want)
		}
	}
}
