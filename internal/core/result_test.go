package core

import (
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/config"
)

func TestParseResult(t *testing.T) {
	cfg := fullConfig(t, nil)
	stage := func(name string) *config.Stage { return (&configView{cfg}).stage(name) }
	typed := Given{Typed: true, Pulls: []string{"source", "catalog"}, Threads: map[string]string{"t1": "source", "t2": "catalog"}}
	untyped := typed
	untyped.Typed = false
	r, err := ParseResult([]byte(`{"verdict":"pass","summary":"planned","issue_type":"bug","scope":["source","catalog"],
	  "actions":[{"type":"comment","body":"see spec"},{"type":"link","relation":"blocked_by","issue":"ENG-7","reason":"x"}]}`), cfg, stage("plan"), untyped)
	if err != nil || r.Verdict != Pass || r.Type != "bug" || len(r.Scope) != 2 || len(r.Actions) != 2 || r.Actions[1].Issue != "ENG-7" {
		t.Errorf("got %+v, %v", r, err)
	}
	r, err = ParseResult([]byte(`{"verdict":"pass","summary":"","actions":[],"change":{"slug":"empty-config-panic","repos":{"source":{"subject":"avoid panic","body":"b","pr_body":"p"}}}}`), cfg, stage("dev"), typed)
	if err != nil || r.Change.Repos["source"].Subject != "avoid panic" {
		t.Errorf("got %+v, %v", r, err)
	}
	r, err = ParseResult([]byte(`{"verdict":"fail","summary":"a bug","actions":[{"type":"review","repo":"source","body":"x",
	  "comments":[{"path":"a.go","line":12,"side":"RIGHT","blocking":true,"body":"nil"}],"resolve":["t1"]}]}`), cfg, stage("review"), typed)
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
			`no repository "app"; actions[0].comments[1]: side "UP"`},
		{"review", `{"verdict":"pass","actions":[{"type":"review","repo":"source","comments":[{"path":"a.go","line":1},{"line":3,"body":"x"}]}]}`,
			"actions[0].comments[0]: body is missing; actions[0].comments[1]: line 3 is of no file"},
		{"review", `{"verdict":"pass","actions":[{"type":"review","repo":"source","body":"x","comments":[{"blocking":true,"body":"x"}]}]}`,
			"the verdict is pass, and a remark of a review is blocking"},
		{"review", `{"verdict":"fail","summary":"x","actions":[{"type":"review","repo":"source","comments":[{"path":"a.go","line":1,"body":"x"}]}]}`,
			"the verdict is fail, and no remark of a review is blocking"},
		{"review", `{"verdict":"fail","summary":"x","actions":[{"type":"review","repo":"source","comments":[{"blocking":true,"body":"x"}]},{"type":"review","repo":"source"}]}`,
			"actions[0]: body is missing, which a review with a blocking remark needs; actions[1]: a second review of source"},
		{"review", `{"verdict":"pass","actions":[{"type":"review","repo":"source","resolve":["t1","t2","t3"]}]}`,
			`actions[0]: "t2" is not a thread of source that the role was given; actions[0]: "t3" is not a thread`},
		{"dev", `{"verdict":"pass","actions":[{"type":"reply"}]}`, "thread is missing; actions[0]: body is missing"},
		{"dev", `{"verdict":"pass","actions":[{"type":"reply","thread":"t9","body":"x"}]}`, `"t9" is not a thread that the role was given`},
	}
	for _, c := range bad {
		if r, err := ParseResult([]byte(c.text), cfg, stage(c.stage), untyped); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %+v, %v; want %q", c.stage, c.text, r, err, c.want)
		}
	}
	if _, err := ParseResult([]byte(`{"verdict":"pass","issue_type":"bug"}`), cfg, stage("plan"), typed); err == nil || !strings.Contains(err.Error(), "the issue has a type") {
		t.Errorf("got %v", err)
	}
}

// A stage that reviews before there is a pull request says no only why.
func TestParseResultWithoutPulls(t *testing.T) {
	cfg := fullConfig(t, nil)
	st := (&configView{cfg}).stage("review")
	if _, err := ParseResult([]byte(`{"verdict":"fail","summary":"x"}`), cfg, st, Given{}); err != nil {
		t.Error(err)
	}
	_, err := ParseResult([]byte(`{"verdict":"fail","summary":"x","actions":[{"type":"review","repo":"source"}]}`), cfg, st, Given{})
	if err == nil || !strings.Contains(err.Error(), "source has no pull request to review") {
		t.Errorf("got %v", err)
	}
	r, err := ParseResult([]byte(`{"verdict":"fail","summary":"x","actions":[{"type":"review","repo":"source","body":"b","comments":[{"blocking":true,"body":"x"}]}]}`),
		cfg, st, Given{Pulls: []string{"source", "catalog"}})
	if err != nil || !r.ReviewOf("source").Blocking() || r.ReviewOf("catalog").Blocking() || r.ReviewOf("catalog").Repo != "catalog" {
		t.Errorf("got %+v, %v", r, err)
	}
}
