package config

import (
	"encoding/json/v2"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/yaml"
)

func readFull(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFull(t *testing.T) {
	c, err := LoadYAML(readFull(t))
	if err != nil {
		t.Fatalf("LoadYAML: %v", err)
	}
	if c.Limits.IssueTokens != 20_000_000 || c.Limits.StageTokens != 5_000_000 {
		t.Errorf("tokens: %d, %d", c.Limits.IssueTokens, c.Limits.StageTokens)
	}
	if time.Duration(c.Limits.StepTimeout) != 2*time.Hour {
		t.Errorf("step_timeout: %v", time.Duration(c.Limits.StepTimeout))
	}
	if got := c.Agents["claude-gateway"].Env["ANTHROPIC_AUTH_TOKEN"].Secret; got != "gateway_token" {
		t.Errorf("env secret: %q", got)
	}
	if got := c.Repos["source"].MergeMethod(); got != "squash" {
		t.Errorf("merge: %q", got)
	}
	resolve := []struct {
		block, profile string
		want           Resolved
	}{
		{"plan", "", Resolved{"claude", "claude", "opus", "high"}},
		{"review", "", Resolved{"codex", "codex", "gpt-codex", "medium"}},
		{"review", "deep", Resolved{"codex", "codex", "gpt-codex", "high"}},
		// Another agent than defaults: what the profile leaves out comes
		// from the agent, not from defaults.
		{"review", "claude-review", Resolved{"claude", "claude", "opus", "medium"}},
		{"dev", "deep", Resolved{"claude", "claude", "opus", "high"}},
		{"merge", "", Resolved{"claude", "claude", "sonnet", "medium"}},
	}
	for _, r := range resolve {
		got, err := c.Resolve(r.block, r.profile)
		if err != nil || got != r.want {
			t.Errorf("Resolve(%q, %q) = %+v, %v; want %+v", r.block, r.profile, got, err, r.want)
		}
	}
	if _, err := c.Resolve("dev", "none"); err == nil {
		t.Error("Resolve with a profile that is not there succeeded")
	}
	for f, want := range map[string]string{"author": "coder-bot", "reviewer": "second", "merger": "first"} {
		if got := c.IdentityFor(f, "deep"); got != want {
			t.Errorf("IdentityFor(%q) = %q, want %q", f, got, want)
		}
	}
	c.Profiles["deep"]["review"] = &Settings{Reviewer: "first"}
	for id, want := range map[string]string{"coder-bot": "author", "second": "reviewer", "first": "reviewer merger", "none": ""} {
		if got := strings.Join(c.Acts(id), " "); got != want {
			t.Errorf("Acts(%q) = %q, want %q", id, got, want)
		}
	}
}

// TestJSON reads the file as the component gets it from OpsTruss.
func TestJSON(t *testing.T) {
	n, err := yaml.Parse(readFull(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(n.Value())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(b); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

// loadWith reads the full file after fn changes it.
func loadWith(t *testing.T, fn func(m map[string]any)) Errors {
	t.Helper()
	n, err := yaml.Parse(readFull(t))
	if err != nil {
		t.Fatal(err)
	}
	m := n.Value().(map[string]any)
	fn(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Load(b)
	if err == nil {
		return nil
	}
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("Load gave %T, not Errors: %v", err, err)
	}
	return errs
}

// at walks into m by keys and indexes.
func at(m map[string]any, keys ...any) any {
	var cur any = m
	for _, k := range keys {
		switch k := k.(type) {
		case string:
			cur = cur.(map[string]any)[k]
		case int:
			cur = cur.([]any)[k]
		}
	}
	return cur
}

func obj(m map[string]any, keys ...any) map[string]any { return at(m, keys...).(map[string]any) }

func TestErrors(t *testing.T) {
	cases := []struct {
		name string
		fn   func(m map[string]any)
		path string
		msg  string
	}{
		{"unknown key", func(m map[string]any) { m["stagez"] = 1 }, "/stagez", `unknown key "stagez"`},
		{"unknown nested key", func(m map[string]any) { obj(m, "stages", 1)["pas"] = "x" }, "/stages/1/pas", `unknown key "pas"`},
		{"unknown key of settings", func(m map[string]any) { obj(m, "defaults", "plan")["modle"] = "x" }, "/defaults/plan/modle", "unknown key"},
		{"wrong type", func(m map[string]any) { obj(m, "limits")["active_issues"] = "three" }, "/limits/active_issues", "must be a whole number, not text"},
		{"list for text", func(m map[string]any) { obj(m, "tracker")["team"] = []any{"ENG"} }, "/tracker/team", "must be text, not a list"},
		{"no version", func(m map[string]any) { delete(m, "version") }, "/version", "missing"},
		{"later version", func(m map[string]any) { m["version"] = 2 }, "/version", "later opstruss-flow"},
		{"version as text", func(m map[string]any) { m["version"] = "1" }, "/version", "whole number"},
		{"tokens", func(m map[string]any) { obj(m, "limits")["issue_tokens"] = "20X" }, "/limits/issue_tokens", "number of tokens"},
		{"stage over issue tokens", func(m map[string]any) { obj(m, "limits")["stage_tokens"] = "30M" }, "/limits/stage_tokens", "more than issue_tokens"},
		{"duration", func(m map[string]any) { obj(m, "limits")["step_timeout"] = "2 hours" }, "/limits/step_timeout", "not a duration"},
		{"long step", func(m map[string]any) { obj(m, "limits")["step_timeout"] = "25h" }, "/limits/step_timeout", "must be 24h or less"},
		{"no active issues", func(m map[string]any) { obj(m, "limits")["active_issues"] = 0 }, "/limits/active_issues", "1 or more"},
		{"team example", func(m map[string]any) { obj(m, "tracker")["team"] = "<TEAM>" }, "/tracker/team", "the example that init wrote"},
		{"team lowercase", func(m map[string]any) { obj(m, "tracker")["team"] = "eng" }, "/tracker/team", "not the key of a team"},
		{"tracker kind", func(m map[string]any) { obj(m, "tracker")["kind"] = "jira" }, "/tracker/kind", "knows linear"},
		{"tracker identity of forge", func(m map[string]any) { obj(m, "tracker")["identity"] = "first" }, "/tracker/identity", "takes linear or linear-app"},
		{"runner kind", func(m map[string]any) { obj(m, "runner")["kind"] = "acp" }, "/runner/kind", "knows orca"},
		{"no repos", func(m map[string]any) { delete(m, "repos") }, "/repos", "at least one"},
		{"repo example", func(m map[string]any) { obj(m, "repos", "source")["url"] = "https://github.com/<owner>/<repo>.git" }, "/repos/source/url", "the example that init wrote"},
		{"repo elsewhere", func(m map[string]any) { obj(m, "repos", "source")["url"] = "https://gitlab.com/acme/app.git" }, "/repos/source/url", "not a repository on GitHub"},
		{"same repo twice", func(m map[string]any) { obj(m, "repos", "source")["url"] = "https://github.com/acme/catalog" }, "/repos/source/url", "same repository as repos.catalog"},
		{"after itself", func(m map[string]any) { obj(m, "repos", "catalog")["after"] = []any{"catalog"} }, "/repos/catalog/after/0", "after itself"},
		{"after circle", func(m map[string]any) { obj(m, "repos", "source")["after"] = []any{"catalog"} }, "/repos", "goes in a circle: catalog → source → catalog"},
		{"after unknown", func(m map[string]any) { obj(m, "repos", "catalog")["after"] = []any{"none"} }, "/repos/catalog/after/0", `no repository "none"`},
		{"merge method", func(m map[string]any) { obj(m, "repos", "source")["merge"] = "ff" }, "/repos/source/merge", "squash, merge, or rebase"},
		{"argv as a line", func(m map[string]any) { obj(m, "repos", "source")["check"] = []any{"make test"} }, "/repos/source/check", "one item each"},
		{"setup file outside", func(m map[string]any) { obj(m, "repos", "source")["setup_files"] = []any{"../go.sum"} }, "/repos/source/setup_files/0", "inside the repository"},
		{"subject pattern", func(m map[string]any) { obj(m, "repos", "catalog", "git")["subject_pattern"] = "(" }, "/repos/catalog/git/subject_pattern", "not a regular expression"},
		{"branch without slug", func(m map[string]any) { obj(m, "git")["branch"] = "{{prefix}}/x" }, "/git/branch", "must hold {{slug}}"},
		{"branch variable", func(m map[string]any) { obj(m, "git")["branch"] = "{{issue}}/{{slug}}" }, "/git/branch", "{{issue}} is not a variable"},
		{"subject max", func(m map[string]any) { obj(m, "git")["subject_max"] = 5 }, "/git/subject_max", "from 20 to 200"},
		{"deny pattern", func(m map[string]any) { obj(m, "publish", "deny", 0)["pattern"] = "(" }, "/publish/deny/0/pattern", "not a regular expression"},
		{"deny surface", func(m map[string]any) { obj(m, "publish", "deny", 0)["in"] = []any{"wiki"} }, "/publish/deny/0/in/0", `"wiki" is not a surface`},
		{"allow two", func(m map[string]any) { obj(m, "publish", "allow", 0)["builtin"] = "flow-words" }, "/publish/allow/0", "exactly one"},
		{"allow builtin", func(m map[string]any) { obj(m, "publish", "allow", 1)["builtin"] = "secrets" }, "/publish/allow/1/builtin", "allow can turn off"},
		{"protect", func(m map[string]any) { m["protect"] = []any{"/etc"} }, "/protect/0", "inside the repository"},
		{"role code", func(m map[string]any) { obj(m, "roles", "planner")["code"] = "none" }, "/roles/planner/code", "neither read nor write"},
		{"role gets", func(m map[string]any) { obj(m, "roles", "planner")["gets"] = []any{"issue", "secrets"} }, "/roles/planner/gets/1", `"secrets" is not a document`},
		{"role action", func(m map[string]any) { obj(m, "roles", "planner", "can")["merge"] = map[string]any{} }, "/roles/planner/can/merge", "not an action"},
		{"create_issue max", func(m map[string]any) { obj(m, "roles", "developer", "can")["create_issue"] = map[string]any{} }, "/roles/developer/can/create_issue/max", "at least 1"},
		{"flow on comment", func(m map[string]any) { obj(m, "roles", "planner", "can")["comment"] = map[string]any{"flow": true} }, "/roles/planner/can/comment/flow", "only create_issue"},
		{"state twice", func(m map[string]any) { obj(m, "states", 1)["key"] = "todo" }, "/states/1/key", "todo twice"},
		{"state name twice", func(m map[string]any) { obj(m, "states", 1)["name"] = "todo" }, "/states/1/name", "twice"},
		{"state order", func(m map[string]any) { obj(m, "states", 1)["type"] = "completed" }, "/states/2/type", "a started state after a completed one"},
		{"state triage", func(m map[string]any) { obj(m, "states", 0)["type"] = "triage" }, "/states/0/type", "cannot be made"},
		{"state color", func(m map[string]any) { obj(m, "states", 0)["color"] = "e2e2e2" }, "/states/0/color", "not a color"},
		{"stage role", func(m map[string]any) { obj(m, "stages", 0)["role"] = "plannr" }, "/stages/0/role", `no role "plannr"`},
		{"stage queue", func(m map[string]any) { obj(m, "stages", 0)["queue"] = "backlog" }, "/stages/0/queue", `no state "backlog"`},
		{"stage queue done", func(m map[string]any) { obj(m, "stages", 0)["queue"] = "done" }, "/stages/0/queue", "completed, which no stage takes issues from"},
		{"stage queue shared", func(m map[string]any) { obj(m, "stages", 3)["queue"] = "ready_to_dev" }, "/stages/3/queue", "the queue of the stage dev too"},
		{"stage queue is working", func(m map[string]any) { obj(m, "stages", 1)["queue"] = "planning" }, "/stages/1/queue", "the working state of the stage plan"},
		{"stage working is queue", func(m map[string]any) { obj(m, "stages", 0)["working"] = "inbox" }, "/stages/0/working", "same state as queue"},
		{"stage name twice", func(m map[string]any) { obj(m, "stages", 3)["name"] = "dev" }, "/stages/3/name", "dev twice"},
		{"stage without pass", func(m map[string]any) { delete(obj(m, "stages", 0), "pass") }, "/stages/0/pass", "missing"},
		{"stage kind", func(m map[string]any) { obj(m, "stages", 0)["kind"] = "gate" }, "/stages/0/kind", "only kind is merge"},
		{"conflict elsewhere", func(m map[string]any) { obj(m, "stages", 0)["conflict"] = "inbox" }, "/stages/0/conflict", "only a stage of kind merge"},
		{"merge without conflict", func(m map[string]any) { delete(obj(m, "stages", 5), "conflict") }, "/stages/5/conflict", "missing"},
		{"requires a document the role lacks", func(m map[string]any) { obj(m, "stages", 1)["requires"] = []any{"tasks"} }, "/stages/1/requires/0", "does not get tasks"},
		{"requires without otherwise", func(m map[string]any) { delete(obj(m, "stages", 2), "otherwise") }, "/stages/2/otherwise", "missing"},
		{"otherwise without requires", func(m map[string]any) { obj(m, "stages", 0)["otherwise"] = "todo" }, "/stages/0/otherwise", "only a stage with requires"},
		{"settings of no stage", func(m map[string]any) { obj(m, "stages", 3)["settings"] = "develop" }, "/stages/3/settings", `no stage "develop"`},
		{"gate workflow", func(m map[string]any) {
			obj(m, "stages", 2)["gate"] = map[string]any{"role": "planner", "workflow": "dispatch"}
		}, "/stages/2/gate/workflow", "a task of the component"},
		{"a type and a profile of one name", func(m map[string]any) { obj(m, "profiles")["docs"] = map[string]any{} }, "/profiles/docs", `"docs" is a type too`},
		{"a type with the name of a label", func(m map[string]any) { obj(m, "types")["run"] = map[string]any{"prefix": "run"} }, "/types/run", `"run" is a label of the group flow too`},
		{"a profile with the name of a group", func(m map[string]any) { obj(m, "profiles")["type"] = map[string]any{} }, "/profiles/type", `"type" is the label group of issue types too`},
		{"the group flow with the name of a type", func(m map[string]any) { obj(m, "flow")["label"] = "bug" }, "/types/bug", `"bug" is the label group of the flow too`},
		{"the group flow with the name of its label", func(m map[string]any) { obj(m, "flow")["label"] = "stopped" }, "/flow/label", `"stopped" is a label of the group stopped too`},
		{"agent kind", func(m map[string]any) { obj(m, "agents", "codex")["kind"] = "gemini" }, "/agents/codex/kind", "knows claude and codex"},
		{"agent model", func(m map[string]any) { obj(m, "agents", "codex")["model"] = "o3" }, "/agents/codex/model", `"o3" is not in models`},
		{"agent env name", func(m map[string]any) { obj(m, "agents", "claude")["env"] = map[string]any{"A-B": "x"} }, "/agents/claude/env/A-B", "not a name of a variable"},
		{"agent env value", func(m map[string]any) {
			obj(m, "agents", "claude")["env"] = map[string]any{"A": map[string]any{"vault": "x"}}
		}, "/agents/claude/env/A", "{secret: <name>}"},
		{"identity kind", func(m map[string]any) { obj(m, "identities", "first")["kind"] = "gitlab" }, "/identities/first/kind", "not a kind of identity"},
		{"app without id", func(m map[string]any) { delete(obj(m, "identities", "coder-bot"), "app_id") }, "/identities/coder-bot/app_id", "missing"},
		{"app_id elsewhere", func(m map[string]any) { obj(m, "identities", "first")["app_id"] = 1 }, "/identities/first/app_id", "only a github-app"},
		{"identity without secret", func(m map[string]any) { delete(obj(m, "identities", "first"), "secret") }, "/identities/first/secret", "missing"},
		{"git email", func(m map[string]any) { obj(m, "identities", "first", "git")["email"] = "first" }, "/identities/first/git/email", "not an email"},
		{"type prefix", func(m map[string]any) { obj(m, "types", "bug")["prefix"] = "Fix" }, "/types/bug/prefix", "lowercase"},
		{"type base", func(m map[string]any) { obj(m, "types", "docs")["base"] = "chore" }, "/types/docs/base", "not a built-in workflow"},
		{"type workflow of no stage", func(m map[string]any) {
			obj(m, "types", "chore")["workflows"] = map[string]any{"develop": "dev-chore"}
		}, "/types/chore/workflows/develop", `no stage "develop"`},
		{"default type", func(m map[string]any) { obj(m, "defaults")["type"] = "story" }, "/defaults/type", `no type "story"`},
		{"settings no stage reads", func(m map[string]any) {
			obj(m, "defaults")["planning"] = map[string]any{"agent": "claude"}
		}, "/defaults/planning", `no stage reads the settings "planning"`},
		{"stage without settings", func(m map[string]any) { delete(obj(m, "defaults"), "plan") }, "/defaults/plan", "for the stage plan: no agent"},
		{"settings agent", func(m map[string]any) { obj(m, "defaults", "plan")["agent"] = "gemini" }, "/defaults/plan/agent", `no agent "gemini"`},
		{"model of another agent", func(m map[string]any) { obj(m, "defaults", "plan")["model"] = "gpt-codex" }, "/defaults/plan/model", "the agent claude has no model"},
		{"profile model", func(m map[string]any) { obj(m, "profiles", "deep", "dev")["model"] = "gpt-codex" }, "/profiles/deep/dev/model", "with profiles.deep: the agent claude has no model"},
		{"profile effort", func(m map[string]any) {
			obj(m, "profiles", "deep")["plan"] = map[string]any{"agent": "codex", "effort": "low"}
		}, "/profiles/deep/plan/effort", `the agent codex has no effort "low"`},
		{"author elsewhere", func(m map[string]any) { obj(m, "defaults", "plan")["author"] = "first" }, "/defaults/plan/author", "dev.author only"},
		{"unknown author", func(m map[string]any) { obj(m, "defaults", "dev")["author"] = "nobody" }, "/defaults/dev/author", `no identity "nobody"`},
		{"author of the tracker", func(m map[string]any) {
			obj(m, "identities")["linear-key"] = map[string]any{"kind": "linear", "secret": "linear"}
			obj(m, "defaults", "dev")["author"] = "linear-key"
		}, "/defaults/dev/author", "of kind linear"},
		{"no author", func(m map[string]any) { delete(obj(m, "defaults", "dev"), "author") }, "/defaults/dev", "missing author: the stage dev needs"},
		{"reviewer is author", func(m map[string]any) { obj(m, "defaults", "review")["reviewer"] = "coder-bot" }, "/defaults/review/reviewer", "the reviewer is the author, coder-bot"},
		{"profile reviewer is author", func(m map[string]any) { obj(m, "profiles", "deep", "review")["reviewer"] = "coder-bot" }, "/profiles/deep/review/reviewer", "with profiles.deep the reviewer is the author"},
		{"language issue", func(m map[string]any) { obj(m, "language")["review"] = "issue" }, "/language/review", "only for tracker and documents"},
		{"language code", func(m map[string]any) { obj(m, "language")["tracker"] = "Indonesian" }, "/language/tracker", "not a language code"},
		{"label group", func(m map[string]any) { obj(m, "flow")["label"] = "type" }, "/flow/label", "label group of issue types"},
		{"work_dir", func(m map[string]any) { obj(m, "flow")["work_dir"] = "work" }, "/flow/work_dir", "absolute path"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			errs := loadWith(t, c.fn)
			for _, e := range errs {
				if e.Path == c.path && strings.Contains(e.Msg, c.msg) {
					return
				}
			}
			t.Errorf("want %s: …%s…; got:\n%v", Display(c.path), c.msg, errs)
		})
	}
}

// TestOneError gives one error for a setting that two stages and every
// profile read.
func TestOneError(t *testing.T) {
	errs := loadWith(t, func(m map[string]any) { obj(m, "defaults", "dev")["model"] = "gpt-codex" })
	if len(errs) != 1 || errs[0].Path != "/defaults/dev/model" || !strings.Contains(errs[0].Msg, "for the stage dev with defaults") {
		t.Errorf("got:\n%v", errs)
	}
}

// TestNulls reads a key with null as left out, as YAML writes a key
// without a value.
func TestNulls(t *testing.T) {
	errs := loadWith(t, func(m map[string]any) {
		m["limits"] = nil
		m["publish"] = nil
		obj(m, "stages", 1)["fail"] = nil
	})
	if errs != nil {
		t.Fatalf("got %v", errs)
	}
}

func TestLines(t *testing.T) {
	src := strings.Replace(string(readFull(t)), "  resumes: 3\n", "  resumes: 3\n  resume: 3\n", 1)
	_, err := LoadYAML([]byte(src))
	var errs Errors
	if !errors.As(err, &errs) || len(errs) != 1 {
		t.Fatalf("got %v", err)
	}
	want := strings.Count(src[:strings.Index(src, "  resume: 3")], "\n") + 1
	if e := errs[0]; e.Line != want || e.Error() != `limits.resume: unknown key "resume"` {
		t.Errorf("got line %d %q, want line %d", e.Line, e.Error(), want)
	}
	_, err = LoadYAML([]byte("version: 1\nstages: [\n"))
	if !errors.As(err, &errs) || errs[0].Line != 2 {
		t.Errorf("an error of YAML: %v", err)
	}
}

func TestParseRepoURL(t *testing.T) {
	for _, u := range []string{
		"https://github.com/acme/app.git", "https://github.com/acme/app", "https://github.com/acme/app/",
		"git@github.com:acme/app.git", "ssh://git@github.com/acme/app.git",
	} {
		owner, name, err := ParseRepoURL(u)
		if err != nil || owner != "acme" || name != "app" {
			t.Errorf("%s: %s/%s %v", u, owner, name, err)
		}
	}
	for _, u := range []string{"https://github.com/acme", "https://github.com/acme/app/tree/main", "http://github.com/acme/app", "github.com/acme/app"} {
		if _, _, err := ParseRepoURL(u); err == nil {
			t.Errorf("%s: no error", u)
		}
	}
}

func TestDisplay(t *testing.T) {
	for ptr, want := range map[string]string{
		"/stages/1/role":   "stages[1].role",
		"/repos/app/url":   "repos.app.url",
		"/agents/a.b/kind": `agents["a.b"].kind`,
		"/x~1y":            "x/y",
	} {
		if got := Display(ptr); got != want {
			t.Errorf("Display(%q) = %q, want %q", ptr, got, want)
		}
	}
}
