package core

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestJudge(t *testing.T) {
	cfg := fullConfig(t, nil)
	cl := func(stage string) Claim { return Claim{V: 1, Issue: "ENG-1", Stage: stage, Attempt: 2} }
	rec := Record{V: 1, Issue: "ENG-1", Stage: "plan", Attempts: map[string]int{"plan": 2}, Since: now}
	j := Judge(cfg, cl("plan"), rec, &Result{Verdict: Pass, Type: "bug", Scope: []string{"source", "catalog"},
		Actions: []Asked{{Type: "comment", Body: "look"}}})
	if j.Stop != "" || j.To != "plan_review" || j.Type != "bug" || !slices.Equal(j.Record.Scope, []string{"catalog", "source"}) || !j.Record.Since.IsZero() {
		t.Errorf("got %+v", j)
	}
	if want := []Post{Note("ENG-1", "comment 0 plan 2", "plan", "look")}; !reflect.DeepEqual(j.Posts, want) {
		t.Errorf("got %+v", j.Posts)
	}
	// A rejection moves the issue back, with why, and counts.
	j = Judge(cfg, cl("plan_review"), rec, &Result{Verdict: Fail, Summary: "no test plan"})
	if j.Stop != "" || j.To != "inbox" || j.Record.Rounds["plan_review"] != 1 || len(j.Posts) != 1 || j.Posts[0].Vars["text"] != "no test plan" || rec.Rounds != nil {
		t.Errorf("got %+v", j)
	}
	// A finish that was cut off and runs again does not count it twice.
	if j = Judge(cfg, cl("plan_review"), j.Record, &Result{Verdict: Fail, Summary: "no test plan"}); j.Record.Rounds["plan_review"] != 1 {
		t.Errorf("got %+v", j)
	}
	full := rec
	full.Rounds = map[string]int{"plan_review": 4}
	if j = Judge(cfg, cl("plan_review"), full, &Result{Verdict: Fail, Summary: "no"}); j.Stop != "" || j.Record.Rounds["plan_review"] != 5 || full.Rounds["plan_review"] != 4 {
		t.Errorf("got %+v", j)
	}
	full.Rounds["plan_review"] = 5
	if j = Judge(cfg, cl("plan_review"), full, &Result{Verdict: Fail, Summary: "no"}); !strings.Contains(j.Stop, "after 5 rejections, which is limits.review_rounds: no") || j.To != "" {
		t.Errorf("got %+v", j)
	}
	for stage, c := range map[string]struct {
		r    Result
		want string
		keep bool
	}{
		"plan":        {Result{Verdict: Fail, Summary: "cannot"}, "the stage plan failed: cannot", false},
		"dev":         {Result{Verdict: NeedsInput, Summary: "which one?"}, "the stage dev needs an answer: which one?", true},
		"plan_review": {Result{Verdict: Wait, Summary: "after ENG-7"}, "waits for another issue, which this version does not link yet", false},
		"review":      {Result{Verdict: Pass, Actions: []Asked{{Type: "review"}}}, "asked for the action review, which this version does not run yet", false},
		"qa":          {Result{Verdict: Pass}, "the stage qa is not in opstruss-flow.yaml any more", false},
	} {
		j := Judge(cfg, cl(stage), rec, &c.r)
		if !strings.Contains(j.Stop, c.want) || j.To != "" || j.KeepWorker != c.keep {
			t.Errorf("%s: %+v", stage, j)
		}
		// What a person answers is for the stage that goes on.
		if !j.Record.Since.Equal(rec.Since) {
			t.Errorf("%s: since %v", stage, j.Record.Since)
		}
	}
}

func TestSpecPost(t *testing.T) {
	cl := Claim{Issue: "ENG-1", Stage: "plan", Attempt: 1}
	p := SpecPost(cl, map[string]string{"spec": "# Spec\n", "plan": strings.Repeat("é", docMost+1)})
	if p.Message != "spec" || p.Vars["spec"] != "# Spec" || p.Vars["tasks"] != "" || !OwnComment("ENG-1", p.ID) {
		t.Errorf("got %+v", p)
	}
	if got := p.Vars["plan"]; !strings.HasSuffix(got, "é\n\n… the whole text is in specs/ENG-1/plan.md.") || len([]rune(got)) > docMost+60 {
		t.Errorf("%d runes", len([]rune(got)))
	}
}
