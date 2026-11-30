package linear

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
)

var states = [][2]string{{"todo", "unstarted"}, {"inbox", "unstarted"}, {"in_progress", "started"}, {"done", "completed"}}

// fake is a fake of Linear with a team ENG, and its tracker.
func fake(t *testing.T, edit func(d *lineartest.Data)) (*Tracker, *lineartest.Server) {
	t.Helper()
	data, applied := lineartest.NewData("ENG", states)
	if edit != nil {
		edit(&data)
	}
	s := lineartest.New(data)
	return &Tracker{Client: Client{URL: s.Start(t), Key: lineartest.Key}, Key: "ENG", Applied: applied}, s
}

func TestIssues(t *testing.T) {
	tr, s := fake(t, func(d *lineartest.Data) {
		// A state that the file does not name.
		d.States = append(d.States, lineartest.State{ID: "state-other", Name: "other", Type: "backlog"})
		is := d.Add("ENG-2", "inbox", "flow:run", "type:bug", "profile:deep", "backend", "area:api")
		is.Priority, is.BlockedBy, is.Related = 2, []string{"ENG-3", "ENG-9", "OPS-8:completed", "OPS-7:started"}, []string{"ENG-1"}
		d.Add("ENG-1", "other", "flow:stopped")
		d.Add("ENG-3", "done")
		d.Add("ENG-9", "in_progress")
		d.Add("ENG-12", "inbox", "flow:run").Archived = true
		d.Add("ENG-13", "todo")
	})
	got, err := tr.Issues(context.Background(), []string{"ENG-1", "ENG-12", "ENG-1", "OPS-13", "junk"})
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Issue{
		{Key: "ENG-1", State: "", StateType: "backlog", Flow: core.FlowStopped},
		{Key: "ENG-2", State: "inbox", StateType: "unstarted", Flow: core.FlowRun, BlockedBy: []string{"ENG-9", "OPS-7"},
			Type: "bug", Profile: "deep", Priority: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if reqs := s.Requests(); len(reqs) != 1 {
		t.Errorf("%d requests", len(reqs))
	}
	// Without a key to look for, only the label picks issues.
	if got, err = tr.Issues(context.Background(), nil); err != nil || len(got) != 1 {
		t.Errorf("got %+v, %v", got, err)
	}
}

// TestProject reads the issues of the project of the workspace, and tells
// apart one that moved out of it, whose work here stays.
func TestProject(t *testing.T) {
	tr, _ := fake(t, func(d *lineartest.Data) {
		d.Add("ENG-1", "inbox", "flow:run").Project = "Billing"
		d.Add("ENG-2", "inbox", "flow:run").Project = "Search"
		d.Add("ENG-3", "inbox", "flow:run")
		d.Add("ENG-4", "inbox", "flow:run")
	})
	tr.Project = "Billing"
	got, err := tr.Issues(context.Background(), []string{"ENG-2", "ENG-4"})
	if err != nil || len(got) != 3 || got[0].Key != "ENG-1" || got[0].Outside || got[1].Key != "ENG-2" || !got[1].Outside || !got[2].Outside {
		t.Errorf("got %+v, %v", got, err)
	}
	tr.Project = ""
	if got, err = tr.Issues(context.Background(), nil); err != nil || len(got) != 4 || got[1].Outside {
		t.Errorf("got %+v, %v", got, err)
	}
}

// TestPages reads every page of issues, and of the relations of an issue
// with many.
func TestPages(t *testing.T) {
	tr, s := fake(t, func(d *lineartest.Data) {
		for i := range 120 {
			d.Add(fmt.Sprintf("ENG-%d", i+1), "inbox", "flow:run")
		}
		is := d.Issue("ENG-60")
		for i := range 70 {
			is.Related = append(is.Related, fmt.Sprintf("OPS-%d:started", i+1))
		}
		is.BlockedBy = []string{"OPS-99:started"}
	})
	got, err := tr.Issues(context.Background(), nil)
	if err != nil || len(got) != 120 {
		t.Fatalf("%d issues, %v", len(got), err)
	}
	if got[1].Key != "ENG-2" || got[119].Key != "ENG-120" {
		t.Errorf("the order: %s, %s", got[1].Key, got[119].Key)
	}
	if b := got[59].BlockedBy; len(b) != 1 || b[0] != "OPS-99" {
		t.Errorf("blocked by %v", b)
	}
	// Three pages of issues, and two more of relations.
	ops := map[string]int{}
	for _, r := range s.Requests() {
		ops[r.Op]++
	}
	if ops["Issues"] != 3 || ops["Relations"] != 2 {
		t.Errorf("requests %v", ops)
	}
}

// TestTeam refuses to read a team that is not there, or that has another
// key now, as a team without issues.
func TestTeam(t *testing.T) {
	tr, s := fake(t, nil)
	tr.Applied.Team = "team-other"
	if _, err := tr.Issues(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no team team-other") {
		t.Errorf("got %v", err)
	}
	tr.Applied.Team = "team-eng"
	s.Edit(func(d *lineartest.Data) { d.Team.Key = "APP" })
	if _, err := tr.Issues(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "has the key APP now") {
		t.Errorf("got %v", err)
	}
}

// TestComplexity keeps every query under what Linear takes, and the query
// of a tick, which runs 120 times an hour, under a fifth of the quota.
func TestComplexity(t *testing.T) {
	for name, q := range map[string]string{"issues": issuesQuery, "relations": relationsQuery, "where": whereQuery, "issue": issueQuery, "board": boardQuery,
		"move": moveMutation, "label": labelMutation, "update": updateCommentMutation, "create": createCommentMutation} {
		n, err := lineartest.Complexity(q)
		if err != nil || n > lineartest.MaxComplexity {
			t.Errorf("%s: %d, %v", name, n, err)
		}
		t.Logf("%s: %d points", name, n)
	}
	if n, _ := lineartest.Complexity(issuesQuery); n*120 > 3_000_000/5 {
		t.Errorf("a tick takes %d points", n)
	}
	// The examples of the documentation of Linear.
	for q, want := range map[string]int{
		`query { user(id: "me") { name } }`:                                                      2,
		`query { user(id: "me") { createdIssues { nodes { id title createdAt } } } }`:            66,
		`query { user(id: "me") { createdIssues(first: 10) { nodes { id title createdAt } } } }`: 14,
	} {
		if got, err := lineartest.Complexity(q); err != nil || got != want {
			t.Errorf("%s: %d, %v; want %d", q, got, err, want)
		}
	}
	if _, err := lineartest.Complexity(`query Q($n: Int) { user { issues(first: $n) { nodes { id } } } }`); err == nil {
		t.Error("a first that only a variable gives has no complexity")
	}
}

func TestRead(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	tr, s := fake(t, func(d *lineartest.Data) {
		is := d.Add("ENG-1", "inbox", "flow:run", "type:bug", "backend")
		is.Title, is.Body, is.Priority = "Empty config panics", "Run it with no file.\n\n> quote", 2
		for i := range 60 {
			// The newest comes first from the API.
			d.Comments = append(d.Comments, &lineartest.Comment{ID: fmt.Sprint("c", i), Issue: "ENG-1", Author: "Ann", Body: fmt.Sprint(i), At: at.Add(-time.Duration(i) * time.Minute)})
		}
		d.Comments = append(d.Comments, &lineartest.Comment{ID: "x", Issue: "ENG-2", Body: "other"})
	})
	got, err := tr.Read(ctx, "ENG-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "ENG-1" || got.State != "inbox" || got.Flow != core.FlowRun || got.Type != "bug" || got.Priority != 2 || got.Outside ||
		got.Title != "Empty config panics" || !strings.Contains(got.Body, "> quote") || got.URL == "" {
		t.Errorf("got %+v", got)
	}
	if len(got.Comments) != 60 || got.Comments[0].Body != "59" || got.Comments[59] != (core.Comment{ID: "c0", Author: "Ann", Body: "0", At: at}) {
		t.Errorf("%d comments, from %+v", len(got.Comments), got.Comments[0])
	}
	tr.Project = "Billing"
	if got, err := tr.Read(ctx, "ENG-1"); err != nil || !got.Outside {
		t.Errorf("%+v, %v", got.Issue, err)
	}
	s.Edit(func(d *lineartest.Data) { d.Team.ID = "team-ops" })
	if _, err := tr.Read(ctx, "ENG-1"); err == nil || !strings.Contains(err.Error(), "another team") {
		t.Errorf("got %v", err)
	}
	if _, err := tr.Read(ctx, "ENG-9"); err == nil {
		t.Error("an issue that is not there was read")
	}
}

func TestBoard(t *testing.T) {
	tr, _ := fake(t, func(d *lineartest.Data) {
		for i := range 60 {
			d.Add(fmt.Sprintf("ENG-%d", i+1), "todo")
		}
		is := d.Issue("ENG-3")
		is.Title, is.State, is.BlockedBy, is.Labels = "A thing", "state-in_progress", []string{"ENG-2"}, []string{d.LabelID("flow:stopped"), d.LabelID("type:bug")}
		d.Issue("ENG-5").State = "state-done"
		d.Issue("ENG-6").Project = "Billing"
	})
	got, err := tr.Board(context.Background())
	if err != nil || len(got) != 59 || got[1].Key != "ENG-2" {
		t.Fatalf("%d issues, %v", len(got), err)
	}
	if want := (core.BoardIssue{Key: "ENG-3", Title: "A thing", State: "in_progress", Flow: core.FlowStopped, BlockedBy: []string{"ENG-2"}}); !reflect.DeepEqual(got[2], want) {
		t.Errorf("got %+v", got[2])
	}
	tr.Project = "Billing"
	if got, err := tr.Board(context.Background()); err != nil || len(got) != 1 || got[0].Key != "ENG-6" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestMove(t *testing.T) {
	ctx := context.Background()
	tr, s := fake(t, func(d *lineartest.Data) { d.Add("ENG-1", "inbox", "flow:run") })
	state := func() (name string) {
		s.Edit(func(d *lineartest.Data) { name = d.StateName(d.Issue("ENG-1")) })
		return name
	}
	for range 2 {
		// The second finds the issue there already.
		if moved, err := tr.Move(ctx, "ENG-1", "inbox", "in_progress"); err != nil || !moved || state() != "in_progress" {
			t.Errorf("%v, %v: in %s", moved, err, state())
		}
	}
	// A person moved it.
	if moved, err := tr.Move(ctx, "ENG-1", "inbox", "done"); err != nil || moved || state() != "in_progress" {
		t.Errorf("%v, %v: in %s", moved, err, state())
	}
	if _, err := tr.Move(ctx, "ENG-1", "in_progress", "qa"); err == nil || !strings.Contains(err.Error(), `no state "qa"`) {
		t.Errorf("got %v", err)
	}
	if _, err := tr.Move(ctx, "ENG-9", "inbox", "done"); err == nil {
		t.Error("an issue that is not there moved")
	}
}

func TestStop(t *testing.T) {
	ctx := context.Background()
	tr, s := fake(t, func(d *lineartest.Data) {
		d.Add("ENG-1", "inbox", "flow:run", "type:bug", "backend")
		d.Add("ENG-2", "inbox", "type:bug")
	})
	labels := func(key string) (names []string) {
		s.Edit(func(d *lineartest.Data) { names = d.LabelNames(d.Issue(key)) })
		return names
	}
	for range 2 {
		if err := tr.Stop(ctx, "ENG-1"); err != nil || !slices.Equal(labels("ENG-1"), []string{"backend", "flow:stopped", "type:bug"}) {
			t.Errorf("%v: %v", err, labels("ENG-1"))
		}
	}
	// A person took the issue out of the flow: it stays out.
	if err := tr.Stop(ctx, "ENG-2"); err != nil || !slices.Equal(labels("ENG-2"), []string{"type:bug"}) {
		t.Errorf("%v: %v", err, labels("ENG-2"))
	}
	// An answer that changed nothing is not a stop.
	s.Edit(func(d *lineartest.Data) { d.Issue("ENG-2").Labels = []string{d.LabelID("flow:run")} })
	s.Fail(lineartest.Failure{Status: 200, Body: `{"data":{"issue":{"state":{"id":"x"},"labels":{"nodes":[{"id":"label-flow-run"}]}}}}`},
		lineartest.Failure{Status: 200, Body: `{"data":{"issueUpdate":{"success":true,"issue":{"labels":{"nodes":[{"id":"label-flow-run"}]}}}}}`})
	if err := tr.Stop(ctx, "ENG-2"); err == nil || !strings.Contains(err.Error(), "in the group flow did not change") {
		t.Errorf("got %v", err)
	}
}

func TestSetType(t *testing.T) {
	ctx := context.Background()
	tr, s := fake(t, func(d *lineartest.Data) {
		d.Add("ENG-1", "inbox", "flow:run", "backend")
		d.Add("ENG-2", "inbox", "type:docs")
	})
	tr.Applied.Labels[tracker.GroupType]["bug"] = "label-type-bug"
	s.Edit(func(d *lineartest.Data) { d.LabelID("type:bug") })
	labels := func(key string) (names []string) {
		s.Edit(func(d *lineartest.Data) { names = d.LabelNames(d.Issue(key)) })
		return names
	}
	for range 2 {
		if err := tr.SetType(ctx, "ENG-1", "bug"); err != nil || !slices.Equal(labels("ENG-1"), []string{"backend", "flow:run", "type:bug"}) {
			t.Errorf("%v: %v", err, labels("ENG-1"))
		}
	}
	if err := tr.SetType(ctx, "ENG-2", "bug"); err != nil || !slices.Equal(labels("ENG-2"), []string{"type:docs"}) {
		t.Errorf("%v: %v", err, labels("ENG-2"))
	}
	if err := tr.SetType(ctx, "ENG-1", "story"); err == nil || !strings.Contains(err.Error(), "no label for the type story") {
		t.Errorf("got %v", err)
	}
}

func TestComment(t *testing.T) {
	ctx := context.Background()
	tr, s := fake(t, func(d *lineartest.Data) { d.Add("ENG-1", "inbox") })
	id := core.CommentID("ENG-1", "status")
	for i, body := range []string{"one", "two", "two"} {
		if err := tr.Comment(ctx, "ENG-1", id, body); err != nil {
			t.Fatal(err)
		}
		s.Edit(func(d *lineartest.Data) {
			if c := d.CommentsOf("ENG-1"); len(c) != 1 || c[0].ID != id || c[0].Body != body || c[0].Edits != i {
				t.Errorf("%s: %+v", body, c[0])
			}
		})
	}
	if err := tr.Comment(ctx, "ENG-9", core.CommentID("ENG-9", "status"), "x"); err == nil || !strings.Contains(err.Error(), "Issue ENG-9") {
		t.Errorf("got %v", err)
	}
	s.Fail(lineartest.Limited(60))
	n := len(s.Requests())
	if err := tr.Comment(ctx, "ENG-1", id, "x"); !errors.Is(err, ErrRateLimited) || len(s.Requests()) != n+1 {
		t.Errorf("got %v after %d requests", err, len(s.Requests())-n)
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	tr, s := fake(t, nil)
	now := time.UnixMilli(1_800_000_000_000)
	tr.now = func() time.Time { return now }
	limited := lineartest.Limited(0).Body
	for _, c := range []struct {
		name string
		f    lineartest.Failure
		want time.Duration
	}{
		{"Retry-After", lineartest.Limited(120), 2 * time.Minute},
		{"a reset", lineartest.Failure{Status: 400, Header: map[string]string{"X-RateLimit-Requests-Reset": "1800000600000"}, Body: limited}, 10 * time.Minute},
		{"a reset of the complexity", lineartest.Failure{Status: 429, Header: map[string]string{"X-RateLimit-Complexity-Reset": "1800000060000"}, Body: limited}, time.Minute},
		{"a reset that passed", lineartest.Failure{Status: 429, Header: map[string]string{"X-RateLimit-Requests-Reset": "1700000000000"}, Body: limited}, waitDefault},
		{"no header, and no JSON", lineartest.Failure{Status: 429, Body: `slow down`}, waitDefault},
		{"too short", lineartest.Limited(1), waitLeast},
		{"too long", lineartest.Limited(86400), waitMost},
	} {
		s.Fail(c.f)
		_, err := tr.Issues(ctx, nil)
		d, ok := tracker.RetryAfter(fmt.Errorf("a tick: %w", err))
		if !errors.Is(err, ErrRateLimited) || !ok || d != c.want {
			t.Errorf("%s: %v, %v, %v", c.name, err, d, ok)
		}
	}
	s.Fail(lineartest.Failure{Status: 200, Body: `{"data":null,"errors":[{"message":"Entity not found","extensions":{"code":"INVALID_INPUT"}}]}`})
	err := tr.Do(ctx, issuesQuery, nil, nil)
	var le *Error
	if !errors.As(err, &le) || le.Code != "INVALID_INPUT" || errors.Is(err, ErrRateLimited) {
		t.Errorf("got %v", err)
	}
	if _, ok := tracker.RetryAfter(err); ok {
		t.Errorf("%v asks to wait", err)
	}
	s.Fail(lineartest.Failure{Status: 502, Body: `<html>bad gateway</html>`})
	if err := tr.Do(ctx, issuesQuery, nil, nil); err == nil || !strings.Contains(err.Error(), "HTTP 502: <html>") {
		t.Errorf("got %v", err)
	}
	s.Fail(lineartest.Failure{Status: 500, Body: `{}`})
	if err := tr.Do(ctx, issuesQuery, nil, nil); err == nil || err.Error() != "linear: HTTP 500" {
		t.Errorf("got %v", err)
	}
	tr.Client.Key, tr.Bearer = "tok", true
	if err := tr.Do(ctx, issuesQuery, nil, nil); err == nil || !strings.Contains(err.Error(), "the key Bearer tok") {
		t.Errorf("got %v", err)
	}
}
