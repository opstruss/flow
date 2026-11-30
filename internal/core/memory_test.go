package core

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
)

func raw(t *testing.T, v any) jsontext.Value {
	t.Helper()
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadMemory(t *testing.T) {
	c := claim("dev", "in_progress", "r1")
	c.Issue = "ENG-1"
	m := ReadMemory(map[string]jsontext.Value{
		"claim-eng-1":   raw(t, c),
		"issue-eng-1":   raw(t, Record{V: 1, Issue: "ENG-1", Stage: "dev", Attempts: map[string]int{"dev": 1}}),
		"stopped-eng-2": raw(t, Stopped{V: 1, Issue: "ENG-2", Reason: "no"}),
		// A name of an agent may hold a -, and need not be like a key.
		"paused-claude-gateway": jsontext.Value(`{"until":"2026-11-29T13:00:00Z"}`),
		"claim-eng-3":           jsontext.Value(`{"v":2,"issue":"ENG-3"}`),
		"issue-eng-4":           jsontext.Value(`{"v":1,"issue":"ENG-5"}`),
		"stopped-eng-6":         jsontext.Value(`"yes"`),
		"issue-eng-7":           jsontext.Value(`{"issue":"ENG-7"}`),
		// Another key of the stack is not of an issue.
		"claim-of-the-day": jsontext.Value(`1`),
		// A field that this build does not know is left.
		"issue-eng-8": jsontext.Value(`{"v":1,"issue":"ENG-8","stage":"plan","later":true}`),
	})
	if got := m.Claims["ENG-1"]; got.Stage != "dev" || got.Run != "r1" || !got.Started.Equal(c.Started) {
		t.Errorf("claim %+v", got)
	}
	if got := m.Records["ENG-1"]; got.Attempts["dev"] != 1 {
		t.Errorf("record %+v", got)
	}
	if got := m.Records["ENG-8"]; got.Stage != "plan" {
		t.Errorf("record %+v", got)
	}
	if got := m.Stopped["ENG-2"]; got.Reason != "no" {
		t.Errorf("stopped %+v", got)
	}
	if !m.Paused["claude-gateway"] || len(m.Paused) != 1 {
		t.Errorf("paused %v", m.Paused)
	}
	if got := slices.Sorted(maps.Keys(m.Unreadable)); !slices.Equal(got, []string{"ENG-3", "ENG-4", "ENG-6", "ENG-7"}) {
		t.Errorf("unreadable %v", m.Unreadable)
	}
	if why := m.Unreadable["ENG-3"]; !strings.Contains(why, "claim-eng-3") || !strings.Contains(why, "later opstruss-flow") {
		t.Errorf("unreadable %q", why)
	}
	if len(m.Claims) != 1 || len(m.Records) != 2 || len(m.Stopped) != 1 {
		t.Errorf("read %+v", m)
	}
}

// TestWrites turns the actions of a tick into what the component writes:
// each names what kv held, also what this build does not know of it.
func TestWrites(t *testing.T) {
	in := input(t)
	at := now.Add(-time.Hour)
	old := jsontext.Value(`{"v":1,"issue":"ENG-1","stage":"dev","run":"r1","attempt":2,"later":true}`)
	kv := map[string]jsontext.Value{
		"claim-eng-1": old, "claim-eng-2": raw(t, Claim{V: 1, Issue: "ENG-2"}), "claim-eng-3": raw(t, Claim{V: 1, Issue: "ENG-3"}),
		"issue-eng-4":   raw(t, Record{V: 1, Issue: "ENG-4", Stage: "dev", Attempts: map[string]int{"dev": 2}, Rounds: map[string]int{"review": 5}, Resumes: map[string]int{"dev": 3}}),
		"stopped-eng-4": raw(t, Stopped{V: 1, Issue: "ENG-4", At: at}),
		"stopped-eng-5": raw(t, Stopped{V: 1, Issue: "ENG-5", At: at}),
	}
	in.Memory = ReadMemory(kv)
	settings := config.Resolved{Agent: "claude", Kind: "claude", Model: "opus", Effort: "high"}
	w := WritesOf(in, kv, []Action{
		{Kind: Leave, Issue: "ENG-9"},
		{Kind: Resume, Issue: "ENG-1", Stage: "dev", Workflow: "builtin", Attempt: 2, Settings: settings, State: "in_progress", Resumes: 1},
		{Kind: Cancel, Issue: "ENG-2", Run: "r2"},
		{Kind: Release, Issue: "ENG-3", Worker: "ctx_3"},
		{Kind: Reinstall, Issue: "ENG-4"},
		{Kind: Reinstall, Issue: "ENG-5"},
		{Kind: NewClaim, Issue: "ENG-5", Stage: "plan", Workflow: "builtin", Attempt: 1, Settings: settings, State: "inbox"},
		{Kind: Hold, Issue: "ENG-6"},
		{Kind: Blocked, Issue: "ENG-7"},
	})
	if got := slices.Sorted(maps.Keys(w.Start)); !slices.Equal(got, []string{"eng-1", "eng-5"}) {
		t.Fatalf("start %v", got)
	}
	want := Claim{V: 1, Issue: "ENG-1", Stage: "dev", Workflow: "builtin", Attempt: 2, Settings: settings, State: "in_progress", Started: now, Resumes: 1}
	if got := w.Start["eng-1"]; got.Claim != want || string(got.Before) != string(old) {
		t.Errorf("resume %+v", got)
	}
	if got := w.Start["eng-5"]; string(got.Before) != "null" || got.Claim.Stage != "plan" || got.Claim.Resumes != 0 {
		t.Errorf("claim %+v", got)
	}
	// A claim always holds run, which the component fills in.
	if b := string(raw(t, w.Start["eng-5"].Claim)); !strings.Contains(b, `"run":""`) || !strings.Contains(b, `"target":""`) {
		t.Errorf("claim %s", b)
	}
	if got := w.Cancel["eng-2"]; got.Run != "r2" || string(got.Claim) != string(kv["claim-eng-2"]) || len(w.Cancel) != 1 {
		t.Errorf("cancel %+v", w.Cancel)
	}
	if got := w.End["eng-3"]; got.Worker != "ctx_3" || string(got.Claim) != string(kv["claim-eng-3"]) || len(w.End) != 1 {
		t.Errorf("end %+v", w.End)
	}
	re := w.Reinstall["eng-4"]
	if re.Record.Stage != "dev" || re.Record.Attempts["dev"] != 2 || re.Record.Rounds != nil || re.Record.Resumes != nil ||
		!re.Record.Since.Equal(at) || !re.Record.Granted.Equal(now) || string(re.Before) != string(kv["issue-eng-4"]) || string(re.Stopped) != string(kv["stopped-eng-4"]) {
		t.Errorf("reinstall %+v", re)
	}
	if re := w.Reinstall["eng-5"]; re.Record.V != 1 || re.Record.Issue != "ENG-5" || string(re.Before) != "null" || len(w.Reinstall) != 2 {
		t.Errorf("reinstall %+v", w.Reinstall)
	}
	// Nothing to do is still an object for each kind.
	if b := string(raw(t, WritesOf(in, kv, nil))); b != `{"cancel":{},"end":{},"reinstall":{},"start":{}}` {
		t.Errorf("no actions: %s", b)
	}
}

func TestActionString(t *testing.T) {
	settings := config.Resolved{Agent: "claude", Model: "opus", Effort: "high"}
	cases := map[string]Action{
		"ENG-1: claim plan, attempt 1, claude opus high":                  {Kind: NewClaim, Issue: "ENG-1", Stage: "plan", Attempt: 1, Settings: settings},
		"ENG-1: resume dev, attempt 2, claude opus high, resume 1":        {Kind: Resume, Issue: "ENG-1", Stage: "dev", Attempt: 2, Settings: settings, Resumes: 1},
		"ENG-1: otherwise dev to inbox: specs/ENG-1/ lacks plan":          {Kind: Otherwise, Issue: "ENG-1", Stage: "dev", To: "inbox", Reason: "specs/ENG-1/ lacks plan"},
		"ENG-1: blocked by ENG-2, ENG-3":                                  {Kind: Blocked, Issue: "ENG-1", Blockers: []string{"ENG-2", "ENG-3"}},
		"ENG-1: cleanup":                                                  {Kind: Cleanup, Issue: "ENG-1"},
		"ENG-1: hold review: no room: limits.active_issues":               {Kind: Hold, Issue: "ENG-1", Stage: "review", Reason: "no room: limits.active_issues"},
		"ENG-1: stop: blocked_by goes in a circle: ENG-1 → ENG-2 → ENG-1": {Kind: Stop, Issue: "ENG-1", Reason: "blocked_by goes in a circle: ENG-1 → ENG-2 → ENG-1"},
		"ENG-1: cancel dev: the issue moved while the stage ran":          {Kind: Cancel, Issue: "ENG-1", Stage: "dev", Run: "r1", Reason: "the issue moved while the stage ran"},
		"ENG-1: continue rework, attempt 3, claude opus high":             {Kind: Continue, Issue: "ENG-1", Stage: "rework", Attempt: 3, Settings: settings},
	}
	for want, a := range cases {
		if got := a.String(); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}
