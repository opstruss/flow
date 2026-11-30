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
		Actions: []Asked{{Type: "comment", Body: "look"}}}, false)
	if j.Stop != "" || j.To != "plan_review" || j.Type != "bug" || !slices.Equal(j.Record.Scope, []string{"catalog", "source"}) || !j.Record.Since.IsZero() {
		t.Errorf("got %+v", j)
	}
	if want := []Post{Note("ENG-1", "comment 0 plan 2", "plan", "look")}; !reflect.DeepEqual(j.Posts, want) {
		t.Errorf("got %+v", j.Posts)
	}
	// A rejection moves the issue back, with why, and counts.
	j = Judge(cfg, cl("plan_review"), rec, &Result{Verdict: Fail, Summary: "no test plan"}, false)
	if j.Stop != "" || j.To != "inbox" || j.Record.Rounds["plan_review"] != 1 || len(j.Posts) != 1 || j.Posts[0].Vars["text"] != "no test plan" || rec.Rounds != nil {
		t.Errorf("got %+v", j)
	}
	// A finish that was cut off and runs again does not count it twice.
	if j = Judge(cfg, cl("plan_review"), j.Record, &Result{Verdict: Fail, Summary: "no test plan"}, false); j.Record.Rounds["plan_review"] != 1 {
		t.Errorf("got %+v", j)
	}
	full := rec
	full.Rounds = map[string]int{"plan_review": 4}
	if j = Judge(cfg, cl("plan_review"), full, &Result{Verdict: Fail, Summary: "no"}, false); j.Stop != "" || j.Record.Rounds["plan_review"] != 5 || full.Rounds["plan_review"] != 4 {
		t.Errorf("got %+v", j)
	}
	full.Rounds["plan_review"] = 5
	if j = Judge(cfg, cl("plan_review"), full, &Result{Verdict: Fail, Summary: "no"}, false); !strings.Contains(j.Stop, "sent the issue back again after 5 times, which is limits.review_rounds: no") || j.To != "" {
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
		"review":      {Result{Verdict: Pass, Actions: []Asked{{Type: "create_issue"}}}, "asked for the action create_issue, which this version does not run yet", false},
		"qa":          {Result{Verdict: Pass}, "the stage qa is not in opstruss-flow.yaml any more", false},
	} {
		j := Judge(cfg, cl(stage), rec, &c.r, false)
		if !strings.Contains(j.Stop, c.want) || j.To != "" || j.KeepWorker != c.keep {
			t.Errorf("%s: %+v", stage, j)
		}
		// What a person answers is for the stage that goes on.
		if !j.Record.Since.Equal(rec.Since) {
			t.Errorf("%s: since %v", stage, j.Record.Since)
		}
	}
}

// A merge that resolved a conflict is reviewed again, and that counts.
func TestJudgeMerge(t *testing.T) {
	cfg := fullConfig(t, nil)
	cl := Claim{V: 1, Issue: "ENG-1", Stage: "merge", Attempt: 1}
	if j := Judge(cfg, cl, Record{}, &Result{Verdict: Pass}, false); j.To != "done" || j.Record.Rounds != nil {
		t.Errorf("got %+v", j)
	}
	j := Judge(cfg, cl, Record{}, &Result{Verdict: Pass}, true)
	if j.To != "ready_review" || j.Record.Rounds["merge"] != 1 {
		t.Errorf("got %+v", j)
	}
	if j = Judge(cfg, cl, j.Record, &Result{Verdict: Pass}, true); j.Record.Rounds["merge"] != 1 {
		t.Errorf("a finish that was cut off counts twice: %+v", j)
	}
	if j = Judge(cfg, cl, Record{Rounds: map[string]int{"merge": 5}}, &Result{Verdict: Pass, Summary: "again"}, true); !strings.Contains(j.Stop, "review_rounds: again") {
		t.Errorf("got %+v", j)
	}
	// The review and the replies are for the forge.
	cl.Stage = "review"
	if j := Judge(cfg, cl, Record{}, &Result{Verdict: Pass, Actions: []Asked{{Type: "review", Repo: "source"}}}, false); j.To != "merge_approval" || len(j.Posts) != 0 {
		t.Errorf("got %+v", j)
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
