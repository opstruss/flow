package linear

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/setup"
	"github.com/opstruss/flow/internal/tracker"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
)

// board is a team for which up runs again and again.
type board struct {
	*lineartest.Server
	t   *testing.T
	set Setup
	// last is what up gave the last time.
	last tracker.Applied
}

func newBoard(t *testing.T, data lineartest.Data) *board {
	t.Helper()
	b, err := os.ReadFile("../../config/testdata/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	s := lineartest.New(data)
	return &board{Server: s, t: t, set: Setup{Client: Client{URL: s.Start(t), Key: lineartest.Key}, Config: cfg}}
}

// plan is what plan shows.
func (b *board) plan() (changes, notes []string) {
	b.t.Helper()
	p, err := b.set.Plan(context.Background(), b.last)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, c := range p.Changes {
		changes = append(changes, c.String())
	}
	return changes, p.Notes
}

// refused is why plan finds no way.
func (b *board) refused() string {
	b.t.Helper()
	p, err := b.set.Plan(context.Background(), b.last)
	if err == nil {
		b.t.Fatalf("a plan: %v", p.Changes)
	}
	return err.Error()
}

// up makes the changes, after which there are none.
func (b *board) up() (changes []string) {
	b.t.Helper()
	p, err := b.set.Plan(context.Background(), b.last)
	if err != nil {
		b.t.Fatal(err)
	}
	out, err := p.Apply(context.Background(), func(c setup.Change) { changes = append(changes, c.String()) })
	if err != nil {
		b.t.Fatal(err)
	}
	if len(changes) != len(p.Changes) {
		b.t.Errorf("%d changes of %d were made", len(changes), len(p.Changes))
	}
	b.last = out.(tracker.Applied)
	if again, _ := b.plan(); len(again) > 0 {
		b.t.Errorf("changes after up: %q", again)
	}
	return changes
}

// order are the states of the team in their order.
func (b *board) order() string {
	d := b.Data()
	var names []string
	for _, st := range d.InOrder() {
		names = append(names, st.Name)
	}
	return strings.Join(names, ", ")
}

// labels are the labels that the team can use, as type:bug.
func (b *board) labels() []string {
	var out []string
	d := b.Data()
	for _, l := range d.Labels {
		name := l.Name
		for _, g := range d.Groups {
			if g.ID == l.Group {
				name = g.Name + ":" + name
			}
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func (b *board) label(name string) lineartest.Label {
	b.t.Helper()
	d := b.Data()
	for _, l := range slices.Concat(d.Groups, d.Labels) {
		if l.Name == name {
			return l
		}
	}
	b.t.Fatalf("no label %s", name)
	return lineartest.Label{}
}

const ordered = "Backlog, Todo, Inbox, Planning, Plan Review, Ready to Dev, In Progress, Ready Review, In Review, Changes Requested, " +
	"Merge Approval, Ready Merge, Merging, Done, Canceled, Duplicate"

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func has(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("%s lacks %q: %s", what, p, text)
		}
	}
}

// A team as Linear makes it gets what it lacks, and keeps what it has.
func TestSetupFresh(t *testing.T) {
	b := newBoard(t, lineartest.Fresh("ENG"))
	b.Edit(func(d *lineartest.Data) {
		d.Teams = []lineartest.Team{{ID: "team-ops", Key: "OPS"}, {ID: "team-app", Key: "APP"}}
	})
	changes, notes := b.plan()
	if len(changes) == 0 || changes[0] != "create state Inbox" {
		t.Errorf("changes %q", changes)
	}
	same(t, "notes", notes, []string{"the team has states that the file does not name, which stay as they are: Backlog, Duplicate"})
	if n := len(b.Requests()); n != 3 {
		t.Errorf("a plan takes %d requests", n)
	}
	made := b.up()
	same(t, "made", made, changes)
	if got := b.order(); got != ordered {
		t.Errorf("states %s", got)
	}
	same(t, "labels", b.labels(), []string{"flow:run", "flow:stopped", "profile:claude-review", "profile:deep",
		"type:bug", "type:chore", "type:docs", "type:feature", "type:refactor"})
	if l := b.label("stopped"); l.Color == "" || !strings.Contains(l.Description, "waits for a person") {
		t.Errorf("stopped is %+v", l)
	}
	d := b.Data()
	if len(b.last.States) != 14 || b.last.States["plan_review"] != d.StateNamed("Plan Review") || b.last.Team != "team-eng" {
		t.Errorf("applied %+v", b.last)
	}
	same(t, "teams", b.last.Teams, []string{"APP", "ENG", "OPS"})
	if b.last.Groups["flow"] != b.label("flow").ID || b.last.Labels["type"]["bug"] != b.label("bug").ID || len(b.last.Labels["flow"]) != 2 {
		t.Errorf("applied %+v", b.last)
	}

	// Without the state of OpsTruss, all of it is taken over by its names.
	before := b.last
	b.last = tracker.Applied{}
	if changes, _ := b.plan(); len(changes) > 0 {
		t.Errorf("changes without a state: %q", changes)
	}
	b.up()
	if !maps.Equal(b.last.States, before.States) || !maps.Equal(b.last.Groups, before.Groups) {
		t.Errorf("applied %+v, before %+v", b.last, before)
	}

	// Another team starts over, and the one before stays as it is.
	b.Edit(func(d *lineartest.Data) {
		fresh := lineartest.Fresh("APP")
		d.Team, d.States, d.Groups, d.Labels = fresh.Team, fresh.States, nil, nil
	})
	b.set.Config.Tracker.Team = "APP"
	if changes := b.up(); len(changes) != len(made) {
		t.Errorf("another team: %q", changes)
	}
}

// What people change is changed back, and what the file changes is changed
// in place.
func TestSetupDrift(t *testing.T) {
	b := newBoard(t, lineartest.Fresh("ENG"))
	b.up()
	id := b.last.States["planning"]
	b.Edit(func(d *lineartest.Data) {
		for i := range d.States {
			switch d.States[i].Name {
			case "Planning":
				d.States[i].Name = "Thinking"
			case "Merging":
				d.States[i].Position = 0.5
			}
		}
		for i := range d.Labels {
			switch d.Labels[i].Name {
			case "docs":
				d.Labels[i].Name = "documentation"
			case "chore":
				// The case of a name is for people.
				d.Labels[i].Name = "Chore"
			case "run":
				d.Labels[i].Group = ""
			}
		}
		for i := range d.Groups {
			switch d.Groups[i].Name {
			case "flow":
				d.Groups[i].Multi = true
			case "type":
				d.Groups[i].Name = "kind"
			}
		}
	})
	same(t, "changes", b.up(), []string{"update state Thinking: name Planning", "update state Merging: order", "update label group flow: single-select",
		"update label run: group flow", "update label documentation: name docs", "update label group kind: name type"})
	if got := b.order(); got != ordered {
		t.Errorf("states %s", got)
	}
	if b.last.States["planning"] != id {
		t.Errorf("planning was %s, and is %s", id, b.last.States["planning"])
	}

	// The names and the order of the file.
	cfg := b.set.Config
	b.Edit(func(d *lineartest.Data) {
		d.Labels = append(d.Labels, lineartest.Label{ID: "x", Name: "spike", Group: b.last.Groups["type"]})
	})
	i := slices.IndexFunc(cfg.States, func(s *config.State) bool { return s.Key == "merge_approval" })
	cfg.States[i].Name, cfg.States[i].Color = "Waits for Merge", "#ABCDEF"
	cfg.States[i], cfg.States[i+1] = cfg.States[i+1], cfg.States[i]
	cfg.Flow.Label = "ops"
	cfg.Types["test"] = &config.Type{Prefix: "test"}
	delete(cfg.Profiles, "deep")
	changes, notes := b.plan()
	same(t, "changes", changes, []string{"update state Merge Approval: name Waits for Merge, color #ABCDEF, order",
		"update label group flow: name ops", "create label type:test"})
	has(t, "notes", strings.Join(notes, "\n"), "the label group type has labels that the file does not name, which stay as they are: spike",
		"the label group profile has labels that the file does not name, which stay as they are: deep")
	b.up()
	has(t, "states", b.order(), "Ready Merge, Waits for Merge, Merging")
	if b.label("ops").ID != b.last.Groups["flow"] {
		t.Errorf("groups %v", b.last.Groups)
	}

	// What a person made in place of something is taken over, as are states
	// and labels that the file names now, and the teams.
	b.Edit(func(d *lineartest.Data) {
		for i := range d.Labels {
			if d.Labels[i].Name == "docs" {
				d.Labels[i].ID = "docs-2"
			}
		}
		d.Teams = []lineartest.Team{{ID: "team-app", Key: "APP"}}
	})
	cfg.Types["spike"] = &config.Type{Prefix: "spike"}
	cfg.States = append([]*config.State{{Key: "backlog", Name: "Backlog", Type: "backlog"}}, cfg.States...)
	same(t, "changes", b.up(), []string{"update state backlog: taken over", "update label type:docs: taken over", "update label type:spike: taken over",
		"update keys of teams: APP, ENG"})
	if b.last.Labels["type"]["docs"] != "docs-2" || b.last.Labels["type"]["spike"] != "x" {
		t.Errorf("types %v", b.last.Labels["type"])
	}

	// A state and a group that are gone are made again.
	b.Edit(func(d *lineartest.Data) {
		d.States = slices.DeleteFunc(d.States, func(st lineartest.State) bool { return st.Name == "Inbox" })
		d.Groups = slices.DeleteFunc(d.Groups, func(g lineartest.Label) bool { return g.Name == "ops" })
		for i := range d.Labels {
			if d.Labels[i].Group == b.last.Groups["flow"] {
				d.Labels[i].Group = ""
			}
		}
	})
	same(t, "changes", b.up(), []string{"create state Inbox", "create label group ops", "update label run: group ops", "update label stopped: group ops"})
	has(t, "states", b.order(), "Todo, Inbox, Planning")
}

// States keep their places when those of the file are in its order, and
// states that the file does not name stay between them.
func TestSetupOrder(t *testing.T) {
	for _, tt := range []struct {
		name string
		// team are the started states of the team, and want are those after up.
		team, file, want string
		moves            int
	}{
		{"new ones between", "A D", "A B C D", "A B C D", 2},
		{"new ones first", "C", "A B C", "A B C", 2},
		{"new ones last", "A", "A B C", "A B C", 2},
		{"all of them new", "x y", "A B", "x y A B", 2},
		{"in order with others", "A x B y C", "A B C", "A x B y C", 0},
		{"one that moved", "B C D A", "A B C D", "A B C D", 1},
		{"one moved down", "D A B C", "A B C D", "A B C D", 1},
		{"turned around", "C B A", "A B C", "A B C", 2},
		{"moved, and new", "C x A", "A B C", "", 2},
	} {
		data := lineartest.Fresh("ENG")
		data.States = slices.DeleteFunc(data.States, func(st lineartest.State) bool { return st.Type == "started" })
		for i, name := range strings.Fields(tt.team) {
			data.States = append(data.States, lineartest.State{ID: "s" + name, Name: name, Type: "started", Color: "#ffffff", Position: float64(i)})
		}
		b := newBoard(t, data)
		states := []*config.State{{Key: "todo", Name: "Todo", Type: "unstarted"}}
		for _, name := range strings.Fields(tt.file) {
			states = append(states, &config.State{Key: strings.ToLower(name), Name: name, Type: "started"})
		}
		b.set.Config.States = append(states, &config.State{Key: "done", Name: "Done", Type: "completed"})
		moves := 0
		for _, c := range b.up() {
			if strings.Contains(c, " state ") {
				moves++
			}
		}
		var names, managed []string
		d := b.Data()
		for _, st := range d.InOrder() {
			if st.Type == "started" {
				names = append(names, st.Name)
				if slices.Contains(strings.Fields(tt.file), st.Name) {
					managed = append(managed, st.Name)
				}
			}
		}
		if got := strings.Join(names, " "); moves != tt.moves || tt.want != "" && got != tt.want || strings.Join(managed, " ") != tt.file {
			t.Errorf("%s: %s after %d changes", tt.name, got, moves)
		}
	}
}

// Linear takes each name of a label once, in any case: the labels that a
// workspace comes with are the types of their names.
func TestSetupLabelsElsewhere(t *testing.T) {
	data := lineartest.Fresh("ENG")
	for i, name := range []string{"Bug", "Feature", "Improvement"} {
		data.Labels = append(data.Labels, lineartest.Label{ID: fmt.Sprintf("w%d", i), Name: name, Workspace: true})
	}
	data.Groups = []lineartest.Label{{ID: "g1", Name: "Area"}, {ID: "g2", Name: "Profile"}}
	data.Labels = append(data.Labels, lineartest.Label{ID: "t1", Name: "docs", Group: "g1"}, lineartest.Label{ID: "t2", Name: "Enterprise", Group: "g2"})
	b := newBoard(t, data)
	b.set.Config.Profiles = nil
	_, notes := b.plan()
	has(t, "notes", strings.Join(notes, "\n"),
		"the type bug is the label Bug of the workspace, which is not in the group type: an issue can have it next to another type",
		"the type docs is the label docs of the team")
	b.up()
	same(t, "labels", b.labels(), []string{"Area:docs", "Bug", "Feature", "Improvement", "Profile:Enterprise", "flow:run", "flow:stopped", "type:chore", "type:refactor"})
	if l := b.last.Labels["type"]; l["bug"] != "w0" || l["feature"] != "w1" || l["docs"] != "t1" || l["chore"] != b.label("chore").ID {
		t.Errorf("types %v", l)
	}
	if _, ok := b.last.Groups["profile"]; ok {
		t.Error("a group profile of the team, without profiles in the file, is taken for that of the flow")
	}
	// A label that is elsewhere keeps the name that people give it, and is
	// told once.
	b.Edit(func(d *lineartest.Data) { d.Labels[0].Name = "Defect" })
	changes, notes := b.plan()
	if len(changes) > 0 || strings.Contains(strings.Join(notes, "\n"), "the type") {
		t.Errorf("changes %q, notes %q", changes, notes)
	}

	// An issue has the type of its label, wherever that is, and is not clear
	// with two of them.
	tr := &Tracker{Client: b.set.Client, Key: "ENG", Applied: b.last}
	run, chore := b.last.Labels["flow"]["run"], b.last.Labels["type"]["chore"]
	b.Edit(func(d *lineartest.Data) {
		d.Labels = append(d.Labels, lineartest.Label{ID: "spike", Name: "Spike", Group: b.last.Groups["type"]})
		for key, labels := range map[string][]string{"ENG-1": {run, "w0", "w2", "t2"}, "ENG-2": {run, chore}, "ENG-3": {run, "w0", chore}, "ENG-4": {run, "spike"}} {
			is := d.Add(key, "Inbox")
			is.Labels = labels
		}
	})
	issues, err := tr.Issues(context.Background(), nil)
	if err != nil || len(issues) != 4 {
		t.Fatalf("issues %+v, %v", issues, err)
	}
	for i, want := range []core.Issue{{Type: "bug"}, {Type: "chore"}, {Type: "bug", Unclear: "the issue has the types bug and chore, and takes one"}, {Type: "Spike"}} {
		if got := issues[i]; got.Type != want.Type || got.Unclear != want.Unclear || got.Flow != core.FlowRun || got.Profile != "" {
			t.Errorf("%s: %+v", got.Key, got)
		}
	}
	// It has a type already, so it gets none.
	if err := tr.SetType(context.Background(), "ENG-1", "chore"); err != nil {
		t.Fatal(err)
	}
	if d := b.Data(); !slices.Contains(d.Issue("ENG-1").Labels, "w0") || slices.Contains(d.Issue("ENG-1").Labels, chore) {
		t.Errorf("labels %v", d.Issue("ENG-1").Labels)
	}
	if err := tr.Stop(context.Background(), "ENG-1"); err != nil {
		t.Fatal(err)
	}
	if d := b.Data(); slices.Contains(d.Issue("ENG-1").Labels, run) || !slices.Contains(d.Issue("ENG-1").Labels, "w0") {
		t.Errorf("labels %v", d.Issue("ENG-1").Labels)
	}

	// Label groups of the workspace are used as they are.
	data = lineartest.Fresh("ENG")
	data.Groups = []lineartest.Label{{ID: "g1", Name: "Type", Workspace: true}, {ID: "g2", Name: "flow", Workspace: true}}
	for i, name := range []string{"Bug", "Chore", "Docs", "Feature", "Refactor", "Other"} {
		data.Labels = append(data.Labels, lineartest.Label{ID: fmt.Sprintf("w%d", i), Name: name, Group: "g1", Workspace: true})
	}
	data.Labels = append(data.Labels, lineartest.Label{ID: "f1", Name: "run", Group: "g2", Workspace: true}, lineartest.Label{ID: "f2", Name: "stopped", Group: "g2", Workspace: true})
	b = newBoard(t, data)
	for _, c := range b.up() {
		if strings.Contains(c, "label") && !strings.Contains(c, "profile") {
			t.Errorf("change %q", c)
		}
	}
	if b.last.Groups["type"] != "g1" || b.last.Labels["type"]["docs"] != "w2" || b.last.Labels["flow"]["run"] != "f1" {
		t.Errorf("applied %+v", b.last)
	}
}

// What cannot be set up says why, and what to do, all at once.
func TestSetupRefused(t *testing.T) {
	label := func(l lineartest.Label) func(d *lineartest.Data) {
		return func(d *lineartest.Data) { d.Labels = append(d.Labels, l) }
	}
	group := func(l lineartest.Label) func(d *lineartest.Data) {
		return func(d *lineartest.Data) { d.Groups = append(d.Groups, l) }
	}
	for _, tt := range []struct {
		name string
		edit func(d *lineartest.Data)
		file func(c *config.Config)
		want []string
	}{
		{"a state of another type", func(d *lineartest.Data) {
			d.States = append(d.States, lineartest.State{ID: "x", Name: "planning", Type: "backlog"}, lineartest.State{ID: "y", Name: "Merging", Type: "completed"})
		}, nil, []string{"the team ENG cannot be set up as opstruss-flow.yaml says: ",
			"\n- the state planning of the team is backlog, and states[2] says started: the type of a state cannot change, so write type: backlog, or rename the one in the team",
			"\n- the state Merging of the team is completed"}},
		{"a team with the states of another", func(d *lineartest.Data) { d.Team.Inherits = true }, nil,
			[]string{"the team takes its states from its parent team, which lacks these as the file has them: Inbox, Planning"}},
		{"no project", nil, func(c *config.Config) { c.Tracker.Project = "Billing" },
			[]string{"the team has no project named Billing, which tracker.project names"}},
		{"no team", nil, func(c *config.Config) { c.Tracker.Team = "OPS" }, []string{"the API key sees no team OPS in Linear; it sees ENG"}},
		{"a label with the name of the group flow", label(lineartest.Label{ID: "x", Name: "Flow", Workspace: true}), nil,
			[]string{"the label Flow of the workspace has the name of the label group flow, which the team needs for run, stopped: rename it, or write another flow.label"}},
		{"a label with the name of the group type", label(lineartest.Label{ID: "x", Name: "type"}), nil,
			[]string{"the label type of the team has the name of the label group type, which the team needs for bug, chore, docs, feature, refactor: rename it"}},
		{"a label run elsewhere", label(lineartest.Label{ID: "x", Name: "Run"}), nil,
			[]string{"the label Run of the team is not in the group flow, where its name is needed: put it there, or rename it"}},
		{"a group with the name of a type", group(lineartest.Label{ID: "x", Name: "Docs"}), nil,
			[]string{"the label group Docs of the team has the name of type docs: rename it"}},
		{"a group of the workspace that lacks labels", group(lineartest.Label{ID: "x", Name: "Type", Workspace: true}), nil,
			[]string{"the label group Type of the workspace lacks bug, chore, docs, feature, refactor: make them there"}},
		{"a group flow of the workspace with several", func(d *lineartest.Data) {
			d.Groups = append(d.Groups, lineartest.Label{ID: "x", Name: "flow", Workspace: true, Multi: true})
			d.Labels = append(d.Labels, lineartest.Label{ID: "y", Name: "run", Group: "x", Workspace: true}, lineartest.Label{ID: "z", Name: "stopped", Group: "x", Workspace: true})
		}, nil, []string{"the label group flow of the workspace lets an issue have several of its labels: make it single-select"}},
	} {
		data := lineartest.Fresh("ENG")
		if tt.edit != nil {
			tt.edit(&data)
		}
		b := newBoard(t, data)
		if tt.file != nil {
			tt.file(b.set.Config)
		}
		has(t, tt.name, b.refused(), tt.want...)
		for _, r := range b.Requests() {
			if strings.HasPrefix(r.Op, "Create") || strings.HasPrefix(r.Op, "Update") {
				t.Errorf("%s: %s", tt.name, r.Op)
			}
		}
	}

	// A team whose parent has the states is set up without them.
	data := lineartest.Fresh("ENG")
	b := newBoard(t, data)
	b.up()
	b.Edit(func(d *lineartest.Data) { d.Team.Inherits, d.Projects = true, []string{"Billing"} })
	b.set.Config.Tracker.Project = "Billing"
	b.set.Config.Types["test"] = &config.Type{Prefix: "test"}
	same(t, "changes", b.up(), []string{"create label type:test"})

	// New names that are taken.
	b = newBoard(t, lineartest.Fresh("ENG"))
	b.up()
	cfg := b.set.Config
	cfg.States[1].Name, cfg.Flow.Label = "Backlog", "bug"
	has(t, "names", b.refused(), "the state Inbox is to be named Backlog, as another state of the team is, which the file does not name: rename that one",
		"the label group flow is to be named bug, as the label bug of the team is: rename that one")
}

// An up that is cut off goes on where it was.
func TestSetupCutOff(t *testing.T) {
	b := newBoard(t, lineartest.Fresh("ENG"))
	all, _ := b.plan()
	p, err := b.set.Plan(context.Background(), b.last)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	_, err = p.Apply(context.Background(), func(setup.Change) {
		if n++; n == 20 {
			b.Fail(lineartest.Limited(60))
		}
	})
	if err == nil || !strings.HasPrefix(err.Error(), all[19]+": linear: RATELIMITED") {
		t.Errorf("cut off with %v", err)
	}
	// Another key may have the right that this one lacks.
	if p, err = b.set.Plan(context.Background(), b.last); err != nil {
		t.Fatal(err)
	}
	b.Fail(lineartest.Failure{Status: 400, Body: `{"errors":[{"message":"You don't have permission","extensions":{"code":"FORBIDDEN"}}]}`})
	if _, err = p.Apply(context.Background(), func(setup.Change) {}); err == nil || !strings.HasSuffix(err.Error(),
		"linear: FORBIDDEN: You don't have permission; the key of another identity can set the team up, which tracker.setup_identity names") {
		t.Errorf("without the right: %v", err)
	}
	same(t, "the rest", b.up(), all[19:])
	if got := b.order(); got != ordered {
		t.Errorf("states %s", got)
	}
}

// The queries of the setup run once for each up.
func TestSetupComplexity(t *testing.T) {
	for name, q := range map[string]string{"viewer": viewerQuery, "teams": teamsQuery, "projects": projectsQuery, "states": statesQuery, "labels": labelsQuery,
		"create state": createStateMutation, "update state": updateStateMutation, "create label": createLabelMutation, "update label": updateLabelMutation} {
		n, err := lineartest.Complexity(q)
		if err != nil || n > 1000 {
			t.Errorf("%s: %d, %v", name, n, err)
		}
		t.Logf("%s: %d points", name, n)
	}
}
