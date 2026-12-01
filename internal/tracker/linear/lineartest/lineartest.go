// Package lineartest is a fake of the API of Linear for tests: one team,
// its states, labels, and issues, which a test sets up and looks at. It
// answers the queries of package linear by their names, and refuses a
// query that Linear would refuse for its complexity.
package lineartest

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opstruss/flow/internal/tracker"
)

// Key is the API key that the fake takes.
const Key = "lin_api_fake"

// Data is what the fake holds.
type Data struct {
	Team Team `json:"team"`
	// Teams are the other teams that the key sees.
	Teams []Team `json:"teams,omitempty"`
	// Projects are the names of the projects of the team.
	Projects []string `json:"projects,omitempty"`
	States   []State  `json:"states"`
	Groups   []Label  `json:"groups"`
	Labels   []Label  `json:"labels"`
	Issues   []*Issue `json:"issues"`
	// Comments are the comments of every issue, in the order they came.
	Comments []*Comment `json:"comments"`
	// Failures are the answers in place of the next ones, one each.
	Failures []Failure `json:"failures,omitempty"`
	// Last numbers what is made.
	Last int `json:"last"`
}

// Team is a team of the fake. One that inherits has the states of its
// parent team, which are not for it to change.
type Team struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Inherits bool   `json:"inherits,omitempty"`
}

// State is a state of the team.
type State struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Color    string  `json:"color"`
	Position float64 `json:"position"`
}

// Label is a label, with its group, or a label group.
type Label struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group,omitempty"`
	// Workspace is true for one of the workspace, which every team can use,
	// and Multi for a group of which an issue can have several labels.
	Workspace   bool   `json:"workspace,omitempty"`
	Multi       bool   `json:"multi,omitempty"`
	Color       string `json:"color,omitempty"`
	Description string `json:"description,omitempty"`
}

// Issue is an issue of the team.
type Issue struct {
	Key      string   `json:"key"`
	State    string   `json:"state"`
	Labels   []string `json:"labels"`
	Priority int      `json:"priority"`
	Project  string   `json:"project"`
	// BlockedBy are the keys of the issues that block it, and Related of
	// those that are related, each in the team, or as OPS-1:started with
	// the type of its state.
	BlockedBy []string `json:"blocked_by"`
	Related   []string `json:"related"`
	Archived  bool     `json:"archived"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
}

// Comment is a comment on an issue.
type Comment struct {
	ID    string `json:"id"`
	Issue string `json:"issue"`
	Body  string `json:"body"`
	// Author is who wrote it: the owner of the key without a name.
	Author string    `json:"author"`
	At     time.Time `json:"at"`
	// Edits counts how often it was given another body.
	Edits int `json:"edits"`
}

// Request is a request that the fake got.
type Request struct {
	Op        string
	Variables map[string]any
}

// Server is the fake.
type Server struct {
	mu       sync.Mutex
	data     Data
	requests []Request
}

// Failure is an answer in place of the next one.
type Failure struct {
	Status int               `json:"status"`
	Header map[string]string `json:"header"`
	Body   string            `json:"body"`
}

// New makes a fake with the data.
func New(data Data) *Server { return &Server{data: data} }

// Start serves the fake until the end of the test, and gives its URL.
func (s *Server) Start(t interface{ Cleanup(func()) }) string {
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv.URL
}

// Limited is an answer of Linear to a call that the quota refused, with
// how long to wait in seconds.
func Limited(seconds int) Failure {
	return Failure{Status: http.StatusTooManyRequests, Header: map[string]string{"Retry-After": strconv.Itoa(seconds)},
		Body: `{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`}
}

// Edit changes the data, as a person would in Linear.
func (s *Server) Edit(fn func(d *Data)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.data)
}

// Data is what the fake holds now.
func (s *Server) Data() Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data
}

// Fail makes the next answers these, one each.
func (s *Server) Fail(f ...Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Failures = append(s.data.Failures, f...)
}

// Requests are the requests that the fake got, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Issue is the issue with the key, or nil.
func (d *Data) Issue(key string) *Issue {
	for _, is := range d.Issues {
		if is.Key == key {
			return is
		}
	}
	return nil
}

// CommentsOf are the comments on the issue with the key.
func (d *Data) CommentsOf(key string) []*Comment {
	var out []*Comment
	for _, c := range d.Comments {
		if c.Issue == key {
			out = append(out, c)
		}
	}
	return out
}

// StateName is the name of the state that an issue is in.
func (d *Data) StateName(is *Issue) string {
	for _, st := range d.States {
		if st.ID == is.State {
			return st.Name
		}
	}
	return ""
}

// StateNamed is the id of the state with a name, in any case.
func (d *Data) StateNamed(name string) string {
	for _, st := range d.States {
		if strings.EqualFold(st.Name, name) {
			return st.ID
		}
	}
	return ""
}

// InOrder are the states of the team as Linear shows them: by their types,
// then by their positions.
func (d *Data) InOrder() []State {
	types := []string{"triage", "backlog", "unstarted", "started", "completed", "canceled", "duplicate"}
	out := slices.Clone(d.States)
	slices.SortStableFunc(out, func(a, b State) int {
		if n := cmp.Compare(slices.Index(types, a.Type), slices.Index(types, b.Type)); n != 0 {
			return n
		}
		return cmp.Compare(a.Position, b.Position)
	})
	return out
}

// LabelNames are the labels of an issue, as flow:run.
func (d *Data) LabelNames(is *Issue) []string {
	var out []string
	for _, id := range is.Labels {
		for _, l := range d.Labels {
			if l.ID != id {
				continue
			}
			name := l.Name
			for _, g := range d.Groups {
				if g.ID == l.Group {
					name = g.Name + ":" + name
				}
			}
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Add adds an issue with the labels in the state, all by their names: a
// label as flow:run.
func (d *Data) Add(key, state string, labels ...string) *Issue {
	is := &Issue{Key: key}
	for _, st := range d.States {
		if st.Name == state {
			is.State = st.ID
		}
	}
	for _, l := range labels {
		is.Labels = append(is.Labels, d.LabelID(l))
	}
	d.Issues = append(d.Issues, is)
	return is
}

// LabelID is the id of a label by its name with its group, as flow:run; an
// unknown one is made.
func (d *Data) LabelID(name string) string {
	group, label, grouped := strings.Cut(name, ":")
	for _, l := range d.Labels {
		if !grouped && strings.EqualFold(l.Name, name) {
			return l.ID
		}
	}
	for _, g := range d.Groups {
		if g.Name != group {
			continue
		}
		for _, l := range d.Labels {
			if strings.EqualFold(l.Name, label) {
				return l.ID
			}
		}
		l := Label{ID: "label-" + group + "-" + label, Name: label, Group: g.ID}
		d.Labels = append(d.Labels, l)
		return l.ID
	}
	l := Label{ID: "label-" + name, Name: name}
	d.Labels = append(d.Labels, l)
	return l.ID
}

// NewData is a team with the key whose states are named by their keys, as
// in the states of opstruss-flow.yaml: each key with the type of its
// state. It comes with what the unit tracker would give for it.
func NewData(key string, states [][2]string) (Data, tracker.Applied) {
	d := Data{Team: Team{ID: "team-" + strings.ToLower(key), Key: key}}
	a := tracker.Applied{Team: d.Team.ID, States: map[string]string{}, Groups: map[string]string{},
		Labels: map[string]map[string]string{}, Teams: []string{key}}
	for i, st := range states {
		d.States = append(d.States, State{ID: "state-" + st[0], Name: st[0], Type: st[1], Color: "#e2e2e2", Position: float64(i)})
		a.States[st[0]] = "state-" + st[0]
	}
	for _, g := range []string{tracker.GroupFlow, tracker.GroupType, tracker.GroupProfile} {
		d.Groups = append(d.Groups, Label{ID: "group-" + g, Name: g})
		a.Groups[g] = "group-" + g
		a.Labels[g] = map[string]string{}
	}
	for _, l := range []string{"run", "stopped"} {
		a.Labels[tracker.GroupFlow][l] = d.LabelID("flow:" + l)
	}
	return d, a
}

// Fresh is a team with the key as Linear makes one.
func Fresh(key string) Data {
	d := Data{Team: Team{ID: "team-" + strings.ToLower(key), Key: key}}
	for i, st := range []State{{Name: "Backlog", Type: "backlog", Color: "#bec2c8"}, {Name: "Todo", Type: "unstarted", Color: "#e2e2e2"},
		{Name: "In Progress", Type: "started", Color: "#f2c94c"}, {Name: "Done", Type: "completed", Color: "#5e6ad2"},
		{Name: "Canceled", Type: "canceled", Color: "#95a2b3"}, {Name: "Duplicate", Type: "duplicate", Color: "#95a2b3"}} {
		st.ID, st.Position = fmt.Sprintf("state-%d", i), float64(i)
		d.States = append(d.States, st)
	}
	return d
}

var opPattern = regexp.MustCompile(`^\s*(?:query|mutation)\s+(\w+)`)

// ServeHTTP answers a request to the GraphQL API.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		answerError(w, http.StatusBadRequest, "BAD_USER_INPUT", err.Error())
		return
	}
	op := ""
	if m := opPattern.FindStringSubmatch(req.Query); m != nil {
		op = m[1]
	}
	s.requests = append(s.requests, Request{Op: op, Variables: req.Variables})
	if len(s.data.Failures) > 0 {
		f := s.data.Failures[0]
		s.data.Failures = s.data.Failures[1:]
		for k, v := range f.Header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(f.Status)
		_, _ = w.Write([]byte(f.Body))
		return
	}
	if got := r.Header.Get("Authorization"); got != Key {
		answerError(w, http.StatusUnauthorized, "AUTHENTICATION_ERROR", "the key "+got)
		return
	}
	switch n, err := Complexity(req.Query); {
	case err != nil:
		answerError(w, http.StatusBadRequest, "GRAPHQL_PARSE_FAILED", err.Error())
		return
	case n > MaxComplexity:
		answerError(w, http.StatusBadRequest, "INVALID_INPUT", fmt.Sprintf("the query is too complex: %d", n))
		return
	}
	handle, ok := handlers[op]
	if !ok {
		answerError(w, http.StatusBadRequest, "INVALID_INPUT", "the fake has no "+op)
		return
	}
	data, err := handle(&s.data, req.Variables)
	if err != nil {
		answerError(w, http.StatusOK, "INVALID_INPUT", err.Error())
		return
	}
	_ = json.MarshalWrite(w, map[string]any{"data": data})
}

func answerError(w http.ResponseWriter, status int, code, msg string) {
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, map[string]any{"errors": []any{map[string]any{"message": msg, "extensions": map[string]any{"code": code}}}})
}

var handlers = map[string]func(d *Data, vars map[string]any) (any, error){
	"Issues": func(d *Data, vars map[string]any) (any, error) {
		if vars["team"] != d.Team.ID {
			return nil, fmt.Errorf("no team %v", vars["team"])
		}
		filter, _ := vars["filter"].(map[string]any)
		var found []any
		for _, is := range d.Issues {
			if !is.Archived && d.matches(is, filter) {
				found = append(found, d.node(is, vars["labels"]))
			}
		}
		page := page(found, vars["after"], 50)
		return map[string]any{"team": map[string]any{"key": d.Team.Key, "issues": page}}, nil
	},
	"Issue": func(d *Data, vars map[string]any) (any, error) {
		is, err := d.issueOf(vars)
		if err != nil {
			return nil, err
		}
		var comments []any
		for _, c := range d.CommentsOf(is.Key) {
			author := c.Author
			if author == "" {
				author = "Owner of the key"
			}
			comments = append(comments, map[string]any{"id": c.ID, "body": c.Body, "createdAt": c.At, "user": map[string]any{"name": author}, "botActor": nil, "parent": nil})
		}
		n := d.node(is, vars["labels"])
		n["title"], n["description"], n["url"] = is.Title, is.Body, "https://linear.app/acme/issue/"+is.Key
		n["team"] = map[string]any{"id": d.Team.ID}
		n["comments"] = page(comments, vars["after"], 50)
		return map[string]any{"issue": n}, nil
	},
	"Board": func(d *Data, vars map[string]any) (any, error) {
		if vars["team"] != d.Team.ID {
			return nil, fmt.Errorf("no team %v", vars["team"])
		}
		closed := texts(at(vars["filter"], "state", "type", "nin"))
		project := at(vars["filter"], "project", "name", "eq")
		var found []any
		for _, is := range d.Issues {
			if is.Archived || slices.Contains(closed, d.stateType(is.State)) || project != nil && project != is.Project {
				continue
			}
			n := d.node(is, vars["labels"])
			n["title"] = is.Title
			found = append(found, n)
		}
		return map[string]any{"team": map[string]any{"issues": page(found, vars["after"], 50)}}, nil
	},
	"Where": func(d *Data, vars map[string]any) (any, error) {
		is, err := d.issueOf(vars)
		if err != nil {
			return nil, err
		}
		return map[string]any{"issue": map[string]any{"state": map[string]any{"id": is.State}, "labels": d.labelIDs(is, vars["labels"])}}, nil
	},
	"Move": func(d *Data, vars map[string]any) (any, error) {
		is, err := d.issueOf(vars)
		if err != nil {
			return nil, err
		}
		state, _ := vars["state"].(string)
		if !slices.ContainsFunc(d.States, func(st State) bool { return st.ID == state }) {
			return nil, fmt.Errorf("no state %s", state)
		}
		is.State = state
		return map[string]any{"issueUpdate": map[string]any{"success": true}}, nil
	},
	"Label": func(d *Data, vars map[string]any) (any, error) {
		is, err := d.issueOf(vars)
		if err != nil {
			return nil, err
		}
		remove, add := texts(vars["remove"]), texts(vars["add"])
		is.Labels = append(slices.DeleteFunc(slices.Clone(is.Labels), func(l string) bool {
			return slices.Contains(remove, l) || slices.Contains(add, l)
		}), add...)
		return map[string]any{"issueUpdate": map[string]any{"success": true,
			"issue": map[string]any{"labels": d.labelIDs(is, vars["labels"])}}}, nil
	},
	"UpdateComment": func(d *Data, vars map[string]any) (any, error) {
		for _, c := range d.Comments {
			if c.ID == vars["id"] {
				c.Body, _ = vars["body"].(string)
				c.Edits++
				return map[string]any{"commentUpdate": map[string]any{"success": true}}, nil
			}
		}
		return nil, fmt.Errorf("no comment %v", vars["id"])
	},
	"CreateComment": func(d *Data, vars map[string]any) (any, error) {
		is, err := d.issueOf(vars)
		if err != nil {
			return nil, err
		}
		id, _ := vars["id"].(string)
		body, _ := vars["body"].(string)
		if slices.ContainsFunc(d.Comments, func(c *Comment) bool { return c.ID == id }) {
			return nil, fmt.Errorf("a comment %s is there", id)
		}
		d.Comments = append(d.Comments, &Comment{ID: id, Issue: is.Key, Body: body, At: time.Now().UTC()})
		return map[string]any{"commentCreate": map[string]any{"success": true}}, nil
	},
	"Relations": func(d *Data, vars map[string]any) (any, error) {
		is, err := d.issueOf(vars)
		if err != nil {
			return nil, err
		}
		return map[string]any{"issue": map[string]any{"inverseRelations": page(d.relations(is), vars["after"], 50)}}, nil
	},
}

// issueOf is the issue that the variables name.
func (d *Data) issueOf(vars map[string]any) (*Issue, error) {
	key, _ := vars["issue"].(string)
	if is := d.Issue(key); is != nil {
		return is, nil
	}
	return nil, fmt.Errorf("no issue: Issue %s", key)
}

// labelsOf are the labels of an issue that match a filter.
func (d *Data) labelsOf(is *Issue, filter any) []Label {
	var out []Label
	for _, id := range is.Labels {
		for _, l := range d.Labels {
			if l.ID == id && d.matchesLabel(l, filter) {
				out = append(out, l)
			}
		}
	}
	return out
}

// labelIDs are the labels of an issue that match a filter, as a connection.
func (d *Data) labelIDs(is *Issue, filter any) map[string]any {
	nodes := []any{}
	for _, l := range d.labelsOf(is, filter) {
		nodes = append(nodes, map[string]any{"id": l.ID})
	}
	return map[string]any{"nodes": nodes}
}

// matchesLabel reports whether a label matches a filter of the shapes that
// package linear writes.
func (d *Data) matchesLabel(l Label, filter any) bool {
	if either, ok := at(filter, "or").([]any); ok {
		return slices.ContainsFunc(either, func(f any) bool { return d.matchesLabel(l, f) })
	}
	if ids, ok := at(filter, "id", "in").([]any); ok {
		return slices.Contains(ids, any(l.ID))
	}
	if ids, ok := at(filter, "parent", "id", "in").([]any); ok {
		return slices.Contains(ids, any(l.Group))
	}
	if null, ok := at(filter, "team", "null").(bool); ok {
		return l.Workspace == null
	}
	return !l.Workspace && at(filter, "team", "id", "eq") == d.Team.ID
}

// matches reports whether an issue matches a filter of the shapes that
// package linear writes.
func (d *Data) matches(is *Issue, filter map[string]any) bool {
	either, _ := filter["or"].([]any)
	if len(either) == 0 {
		return true
	}
	for _, e := range either {
		p := at(e, "project", "name", "eq")
		id, ok := at(e, "labels", "some", "id", "eq").(string)
		if ok && slices.Contains(is.Labels, id) && (p == nil || p == is.Project) {
			return true
		}
		numbers, _ := at(e, "number", "in").([]any)
		_, num, _ := strings.Cut(is.Key, "-")
		for _, n := range numbers {
			if f, ok := n.(float64); ok && strconv.FormatFloat(f, 'f', -1, 64) == num {
				return true
			}
		}
	}
	return false
}

// node is an issue as the query of issues reads it, with the labels that
// match a filter.
func (d *Data) node(is *Issue, filter any) map[string]any {
	labels := []any{}
	for _, l := range d.labelsOf(is, filter) {
		labels = append(labels, map[string]any{"id": l.ID, "name": l.Name, "parent": ref(l.Group)})
	}
	var project any
	if is.Project != "" {
		project = map[string]any{"name": is.Project}
	}
	return map[string]any{"identifier": is.Key, "priority": is.Priority, "project": project,
		"state":  map[string]any{"id": is.State, "type": d.stateType(is.State)},
		"labels": map[string]any{"nodes": labels}, "inverseRelations": page(d.relations(is), nil, 10)}
}

func (d *Data) stateType(id string) string {
	for _, st := range d.States {
		if st.ID == id {
			return st.Type
		}
	}
	return "unstarted"
}

// relations are the relations of other issues to the issue.
func (d *Data) relations(is *Issue) []any {
	out := []any{}
	add := func(typ string, keys []string) {
		for _, k := range keys {
			key, st, ok := strings.Cut(k, ":")
			if other := d.Issue(key); !ok && other != nil {
				st = d.stateType(other.State)
			}
			out = append(out, map[string]any{"type": typ, "issue": map[string]any{"identifier": key, "state": map[string]any{"type": st}}})
		}
	}
	add("related", is.Related)
	add("blocks", is.BlockedBy)
	return out
}

// page is the page of a connection after the cursor.
func page(all []any, after any, first int) map[string]any {
	from := 0
	if s, ok := after.(string); ok {
		from, _ = strconv.Atoi(strings.TrimPrefix(s, "cursor-"))
	}
	from = min(from, len(all))
	to := min(from+first, len(all))
	info := map[string]any{"hasNextPage": to < len(all), "endCursor": nil}
	if to > from {
		info["endCursor"] = fmt.Sprintf("cursor-%d", to)
	}
	return map[string]any{"nodes": append([]any{}, all[from:to]...), "pageInfo": info}
}

// at is what v holds at the keys, or nil.
func at(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func texts(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
