package linear

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/core"
)

// fake answers each request with the next answer, and keeps the requests.
type fake struct {
	answers []string
	status  int
	got     []map[string]any
	auth    []string
}

func (f *fake) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			t.Error(err)
		}
		f.got = append(f.got, req)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		if f.status != 0 {
			w.WriteHeader(f.status)
		}
		answer := `{"data":{}}`
		if len(f.answers) > 0 {
			answer, f.answers = f.answers[0], f.answers[1:]
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv
}

var team = Team{Key: "ENG", States: map[string]string{"inbox": "s-inbox", "in_progress": "s-prog"}, Run: "l-run", Flow: "flow"}

func TestIssues(t *testing.T) {
	f := &fake{answers: []string{
		`{"data":{"issues":{"nodes":[
		  {"identifier":"ENG-2","priority":2,"archivedAt":null,"team":{"key":"ENG"},"state":{"id":"s-inbox","type":"unstarted"},
		   "labels":{"nodes":[{"name":"run","parent":{"name":"flow"}},{"name":"bug","parent":{"name":"type"}},
		     {"name":"deep","parent":{"name":"profile"}},{"name":"backend","parent":null}]},
		   "inverseRelations":{"nodes":[{"type":"blocks","issue":{"identifier":"ENG-9","state":{"type":"started"}}},
		     {"type":"blocks","issue":{"identifier":"ENG-8","state":{"type":"completed"}}},
		     {"type":"related","issue":{"identifier":"ENG-7","state":{"type":"started"}}}]}}],
		  "pageInfo":{"hasNextPage":true,"endCursor":"c1"}}}}`,
		`{"data":{"issues":{"nodes":[
		  {"identifier":"ENG-1","priority":0,"archivedAt":"2026-11-29T00:00:00Z","team":{"key":"ENG"},"state":{"id":"s-other","type":"backlog"},
		   "labels":{"nodes":[{"name":"stopped","parent":{"name":"flow"}}]},"inverseRelations":{"nodes":[]}}],
		  "pageInfo":{"hasNextPage":false,"endCursor":null}}}}`,
	}}
	c := &Client{URL: f.server(t).URL, Key: "lin_api_x"}
	got, err := c.Issues(context.Background(), team, []string{"ENG-1", "ENG-12", "OPS-3", "junk"})
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Issue{
		{Key: "ENG-1", Team: "ENG", State: "", StateType: "backlog", Flow: core.FlowStopped, Gone: true},
		{Key: "ENG-2", Team: "ENG", State: "inbox", StateType: "unstarted", Flow: core.FlowRun, BlockedBy: []string{"ENG-9"},
			Type: "bug", Profile: "deep", Priority: 2},
	}
	if len(got) != 2 || !equal(got[0], want[0]) || !equal(got[1], want[1]) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if len(f.got) != 2 || f.auth[0] != "lin_api_x" {
		t.Fatalf("requests %v, auth %v", len(f.got), f.auth)
	}
	vars := f.got[0]["variables"].(map[string]any)
	if vars["team"] != "ENG" || vars["run"] != "l-run" || vars["after"] != nil ||
		!slices.Equal(vars["numbers"].([]any), []any{1.0, 12.0}) {
		t.Errorf("variables %v", vars)
	}
	if after := f.got[1]["variables"].(map[string]any)["after"]; after != "c1" {
		t.Errorf("the second page after %v", after)
	}
	if q := f.got[0]["query"].(string); !strings.Contains(q, "inverseRelations") {
		t.Errorf("query %s", q)
	}
}

func equal(a, b core.Issue) bool {
	return a.Key == b.Key && a.Team == b.Team && a.State == b.State && a.StateType == b.StateType && a.Flow == b.Flow &&
		slices.Equal(a.BlockedBy, b.BlockedBy) && a.Type == b.Type && a.Profile == b.Profile && a.Priority == b.Priority && a.Gone == b.Gone
}

func TestErrors(t *testing.T) {
	f := &fake{status: 400, answers: []string{`{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`}}
	c := &Client{URL: f.server(t).URL, Key: "tok", Bearer: true}
	err := c.Do(context.Background(), "query { viewer { id } }", nil, nil)
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("got %v", err)
	}
	if f.auth[0] != "Bearer tok" {
		t.Errorf("auth %q", f.auth[0])
	}
	f = &fake{answers: []string{`{"data":null,"errors":[{"message":"Entity not found","extensions":{"code":"INVALID_INPUT"}}]}`}}
	c = &Client{URL: f.server(t).URL, Key: "k"}
	err = c.Do(context.Background(), "query { x }", nil, nil)
	var le *Error
	if !errors.As(err, &le) || le.Code != "INVALID_INPUT" || errors.Is(err, ErrRateLimited) {
		t.Errorf("got %v", err)
	}
	f = &fake{status: 502, answers: []string{`<html>bad gateway</html>`}}
	c = &Client{URL: f.server(t).URL, Key: "k"}
	if err := c.Do(context.Background(), "query { x }", nil, nil); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("got %v", err)
	}
}
