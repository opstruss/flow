package core

import (
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/config"
)

func TestParseResult(t *testing.T) {
	cfg := fullConfig(t, nil)
	stage := func(name string) *config.Stage { return (&configView{cfg}).stage(name) }
	r, err := ParseResult([]byte(`{"verdict":"pass","summary":"planned","issue_type":"bug","scope":["source","catalog"],
	  "actions":[{"type":"comment","body":"see spec"},{"type":"link","relation":"blocked_by","issue":"ENG-7","reason":"x"}]}`), cfg, stage("plan"), false)
	if err != nil || r.Verdict != Pass || r.Type != "bug" || len(r.Scope) != 2 || len(r.Actions) != 2 || r.Actions[1].Issue != "ENG-7" {
		t.Errorf("got %+v, %v", r, err)
	}
	r, err = ParseResult([]byte(`{"verdict":"pass","summary":"","actions":[],"change":{"slug":"empty-config-panic","repos":{"source":{"subject":"avoid panic","body":"b","pr_body":"p"}}}}`), cfg, stage("dev"), true)
	if err != nil || r.Change.Repos["source"].Subject != "avoid panic" {
		t.Errorf("got %+v, %v", r, err)
	}
	r, err = ParseResult([]byte(`{"verdict":"fail","summary":"a bug","actions":[{"type":"review","repo":"source","body":"x",
	  "comments":[{"path":"a.go","line":12,"side":"RIGHT","blocking":true,"body":"nil"}],"resolve":["t1"]}]}`), cfg, stage("review"), true)
	if err != nil || !r.Actions[0].Comments[0].Blocking {
		t.Errorf("got %+v, %v", r, err)
	}
	bad := []struct{ stage, text, want string }{
		{"plan", `nothing`, "result.json is not JSON"},
		{"plan", `{"verdict":"pass","sumary":"x"}`, "unknown key sumary"},
		{"plan", `{"verdict":"pass","actions":[{"type":"comment","body":"x","who":1}]}`, "unknown key actions[0].who"},
		{"plan", `{"verdict":"pass","scope":"source"}`, "scope is not of its type"},
		{"plan", `{"summary":"x"}`, "verdict is missing"},
		{"plan", `{"verdict":"ok","summary":"x"}`, `verdict "ok" is none of`},
		{"plan", `{"verdict":"needs_input"}`, "summary is missing, which says why the verdict is needs_input"},
		{"plan", `{"verdict":"pass","scope":["app"]}`, `scope: no repository "app"`},
		{"plan", `{"verdict":"pass","issue_type":"story"}`, `issue_type: no type "story"; types are: bug, chore,`},
		{"dev", `{"verdict":"pass","scope":["source"],"issue_type":"bug"}`, "scope is only for the stage that plans; issue_type is only"},
		{"review", `{"verdict":"pass","change":{"slug":"x","repos":{}}}`, "change is only for a role that writes code"},
		{"dev", `{"verdict":"pass","change":{"slug":"Fix_It","repos":{"source":{"subject":"a"}}}}`, `change.slug "Fix_It" is not lowercase`},
		{"dev", `{"verdict":"pass","change":{"slug":"x","repos":{"app":{"subject":"a"},"source":{"subject":" "},"catalog":{"subject":"a\nb"}}}}`,
			`change.repos: no repository "app"; change.repos.catalog: subject is more than a line; change.repos.source: subject is missing`},
		{"plan", `{"verdict":"pass","actions":[{"type":"deploy"},{"type":"review","repo":"source"}]}`, `actions[0]: "deploy" is not an action; actions are: create_issue, link, comment, review, reply; actions[1]: the role planner may not ask for review`},
		{"dev", `{"verdict":"pass","actions":[{"type":"create_issue","key":"a","title":"t","body":"b"},{"type":"create_issue","key":"b","title":"t","body":"b"},
		  {"type":"create_issue","key":"c","title":"t","body":"b","kind":"story"},{"type":"create_issue","key":"d","title":"t","body":"b"}]}`,
			`actions[2]: no type "story"; actions[3]: more than 3 of create_issue`},
		{"plan", `{"verdict":"pass","actions":[{"type":"link","relation":"blocks","issue":"eng"},{"type":"comment"}]}`,
			`relation "blocks" is neither blocked_by nor related; actions[0]: "eng" is not the key of an issue; actions[1]: body is missing`},
		{"review", `{"verdict":"pass","actions":[{"type":"review","repo":"app","comments":[{"path":"a.go","line":0,"body":"x"},{"path":"a.go","line":1,"side":"UP","body":"x"}]}]}`,
			`no repository "app"; actions[0].comments[0]: a remark has path, line, and body; actions[0].comments[1]: side "UP"`},
		{"dev", `{"verdict":"pass","actions":[{"type":"reply"}]}`, "thread is missing; actions[0]: body is missing"},
	}
	for _, c := range bad {
		if r, err := ParseResult([]byte(c.text), cfg, stage(c.stage), false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %+v, %v; want %q", c.stage, c.text, r, err, c.want)
		}
	}
	if _, err := ParseResult([]byte(`{"verdict":"pass","issue_type":"bug"}`), cfg, stage("plan"), true); err == nil || !strings.Contains(err.Error(), "the issue has a type") {
		t.Errorf("got %v", err)
	}
}
