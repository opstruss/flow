package linear

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/setup"
	"github.com/opstruss/flow/internal/tracker"
)

// Setup makes of a team of Linear what a workspace needs: the states of the
// file, and the label groups flow, type, and profile with their labels. What
// has the names already is taken over, and nothing is removed.
type Setup struct {
	Client
	Config *config.Config
}

const viewerQuery = `query Viewer { viewer { displayName } }`

const teamsQuery = `query Teams($after: String) {
  teams(first: 100, after: $after) {
    nodes { id key inheritWorkflowStatuses }
    pageInfo { hasNextPage endCursor }
  }
}`

const projectsQuery = `query Projects($team: String!, $name: String!) {
  team(id: $team) { projects(first: 1, filter: {name: {eq: $name}}) { nodes { id } } }
}`

const statesQuery = `query States($team: String!, $after: String) {
  team(id: $team) {
    states(first: 100, after: $after) {
      nodes { id name type color position }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

// The labels that a team can use are its own and those of the workspace.
const labelsQuery = `query Labels($filter: IssueLabelFilter!, $after: String) {
  issueLabels(first: 100, after: $after, filter: $filter) {
    nodes { id name isGroup groupType parent { id } team { id } }
    pageInfo { hasNextPage endCursor }
  }
}`

const createStateMutation = `mutation CreateState($input: WorkflowStateCreateInput!) {
  workflowStateCreate(input: $input) { success workflowState { id } }
}`

const updateStateMutation = `mutation UpdateState($id: String!, $input: WorkflowStateUpdateInput!) {
  workflowStateUpdate(id: $id, input: $input) { success }
}`

const createLabelMutation = `mutation CreateLabel($input: IssueLabelCreateInput!) {
  issueLabelCreate(input: $input) { success issueLabel { id } }
}`

const updateLabelMutation = `mutation UpdateLabel($id: String!, $input: IssueLabelUpdateInput!) {
  issueLabelUpdate(id: $id, input: $input) { success }
}`

// Viewer is the name of the account of the credential.
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var data struct {
		Viewer struct {
			DisplayName string `json:"displayName"`
		} `json:"viewer"`
	}
	err := c.Do(ctx, viewerQuery, nil, &data)
	return data.Viewer.DisplayName, err
}

// Team is a team that a credential sees.
type Team struct {
	ID  string `json:"id"`
	Key string `json:"key"`
	// Inherits is true for a team whose states are those of its parent team.
	Inherits bool `json:"inheritWorkflowStatuses"`
}

// Teams reads the teams that the credential sees.
func (c *Client) Teams(ctx context.Context) ([]Team, error) {
	var out []Team
	var after any
	for {
		var data struct {
			Teams struct {
				Nodes    []Team   `json:"nodes"`
				PageInfo pageInfo `json:"pageInfo"`
			} `json:"teams"`
		}
		if err := c.Do(ctx, teamsQuery, map[string]any{"after": after}, &data); err != nil {
			return nil, err
		}
		out = append(out, data.Teams.Nodes...)
		if after = data.Teams.PageInfo.next(); after == nil {
			return out, nil
		}
	}
}

// TeamOf picks the team with the key.
func TeamOf(teams []Team, key string) (Team, error) {
	var keys []string
	for _, t := range teams {
		if t.Key == key {
			return t, nil
		}
		keys = append(keys, t.Key)
	}
	slices.Sort(keys)
	sees := "it sees none"
	if len(keys) > 0 {
		sees = "it sees " + strings.Join(keys, ", ")
	}
	return Team{}, fmt.Errorf("the API key sees no team %s in Linear; %s", key, sees)
}

// state is a state of a team.
type state struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Color    string  `json:"color"`
	Position float64 `json:"position"`
}

// ref is what another object names.
type ref struct {
	ID string `json:"id"`
}

// label is a label, or a label group, of a team, or of the workspace when it
// has no team.
type label struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsGroup   bool   `json:"isGroup"`
	GroupType string `json:"groupType"`
	Parent    *ref   `json:"parent"`
	Team      *ref   `json:"team"`
}

// in reports whether the label is in a group.
func (l *label) in(group *label) bool {
	return group != nil && l.Parent != nil && l.Parent.ID == group.ID
}

// of says whose a label is.
func (l *label) of() string {
	if l.Team == nil {
		return l.Name + " of the workspace"
	}
	return l.Name + " of the team"
}

func (s *Setup) readStates(ctx context.Context, team string) ([]state, error) {
	var out []state
	vars := map[string]any{"team": team, "after": nil}
	for {
		var data struct {
			Team struct {
				States struct {
					Nodes    []state  `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"states"`
			} `json:"team"`
		}
		if err := s.Do(ctx, statesQuery, vars, &data); err != nil {
			return nil, err
		}
		out = append(out, data.Team.States.Nodes...)
		if vars["after"] = data.Team.States.PageInfo.next(); vars["after"] == nil {
			return out, nil
		}
	}
}

func (s *Setup) readLabels(ctx context.Context, team string) ([]*label, error) {
	var out []*label
	vars := map[string]any{"after": nil, "filter": map[string]any{"or": []any{
		map[string]any{"team": map[string]any{"id": map[string]any{"eq": team}}},
		map[string]any{"team": map[string]any{"null": true}},
	}}}
	for {
		var data struct {
			Labels struct {
				Nodes    []*label `json:"nodes"`
				PageInfo pageInfo `json:"pageInfo"`
			} `json:"issueLabels"`
		}
		if err := s.Do(ctx, labelsQuery, vars, &data); err != nil {
			return nil, err
		}
		out = append(out, data.Labels.Nodes...)
		if vars["after"] = data.Labels.PageInfo.next(); vars["after"] == nil {
			return out, nil
		}
	}
}

// hasProject reports whether the team has a project with the name.
func (s *Setup) hasProject(ctx context.Context, team, name string) (bool, error) {
	var data struct {
		Team struct {
			Projects struct {
				Nodes []ref `json:"nodes"`
			} `json:"projects"`
		} `json:"team"`
	}
	err := s.Do(ctx, projectsQuery, map[string]any{"team": team, "name": name}, &data)
	return len(data.Team.Projects.Nodes) > 0, err
}

// createState makes a state, and gives its id.
func (s *Setup) createState(ctx context.Context, input map[string]any) (string, error) {
	var data struct {
		Create struct {
			Success bool `json:"success"`
			State   ref  `json:"workflowState"`
		} `json:"workflowStateCreate"`
	}
	err := s.Do(ctx, createStateMutation, map[string]any{"input": input}, &data)
	return made(data.Create.State.ID, data.Create.Success, "state", input, err)
}

func (s *Setup) updateState(ctx context.Context, id string, input map[string]any) error {
	var data struct {
		Update struct {
			Success bool `json:"success"`
		} `json:"workflowStateUpdate"`
	}
	err := s.Do(ctx, updateStateMutation, map[string]any{"id": id, "input": input}, &data)
	_, err = made(id, data.Update.Success, "state", input, err)
	return err
}

// createLabel makes a label, or a label group, and gives its id.
func (s *Setup) createLabel(ctx context.Context, input map[string]any) (string, error) {
	var data struct {
		Create struct {
			Success bool `json:"success"`
			Label   ref  `json:"issueLabel"`
		} `json:"issueLabelCreate"`
	}
	err := s.Do(ctx, createLabelMutation, map[string]any{"input": input}, &data)
	return made(data.Create.Label.ID, data.Create.Success, "label", input, err)
}

func (s *Setup) updateLabel(ctx context.Context, id string, input map[string]any) error {
	var data struct {
		Update struct {
			Success bool `json:"success"`
		} `json:"issueLabelUpdate"`
	}
	err := s.Do(ctx, updateLabelMutation, map[string]any{"id": id, "input": input}, &data)
	_, err = made(id, data.Update.Success, "label", input, err)
	return err
}

// made is the id of what was made or changed, when it was.
func made(id string, success bool, what string, input map[string]any, err error) (string, error) {
	switch {
	case err != nil:
		return "", err
	case !success || id == "":
		return "", fmt.Errorf("linear: the %s was not set to %v", what, input)
	}
	return id, nil
}

// Plan finds out what the team lacks. last is what up gave before: it names
// the states and labels by their ids, whatever their names are by now.
func (s *Setup) Plan(ctx context.Context, last tracker.Applied) (*setup.Plan, error) {
	teams, err := s.Teams(ctx)
	if err != nil {
		return nil, err
	}
	team, err := TeamOf(teams, s.Config.Tracker.Team)
	if err != nil {
		return nil, err
	}
	if last.Team != team.ID {
		last = tracker.Applied{}
	}
	b := &builder{Setup: s, team: team, last: last, applied: tracker.Applied{
		Team: team.ID, States: map[string]string{}, Groups: map[string]string{}, Labels: map[string]map[string]string{}}}
	for _, t := range teams {
		b.applied.Teams = append(b.applied.Teams, t.Key)
	}
	slices.Sort(b.applied.Teams)
	if p := s.Config.Tracker.Project; p != "" {
		switch ok, err := s.hasProject(ctx, team.ID, p); {
		case err != nil:
			return nil, err
		case !ok:
			b.problem("the team has no project named %s, which tracker.project names", p)
		}
	}
	states, err := s.readStates(ctx, team.ID)
	if err != nil {
		return nil, err
	}
	labels, err := s.readLabels(ctx, team.ID)
	if err != nil {
		return nil, err
	}
	b.states(states)
	b.labels(labels)
	if last.Team != "" {
		b.takeOver()
	}
	if len(b.problems) > 0 {
		return nil, fmt.Errorf("the team %s cannot be set up as opstruss-flow.yaml says: %w", team.Key, b.problems)
	}
	plan := &setup.Plan{Notes: b.notes}
	for _, o := range b.ops {
		plan.Changes = append(plan.Changes, o.Change)
	}
	plan.Apply = func(ctx context.Context, tell func(setup.Change)) (any, error) {
		for _, o := range b.ops {
			tell(o.Change)
			if err := o.do(ctx); err != nil {
				var le *Error
				if errors.As(err, &le) && le.Code == codeForbidden {
					err = fmt.Errorf("%w; the key of another identity can set the team up, which tracker.setup_identity names", err)
				}
				return nil, fmt.Errorf("%s: %w", o.Change, err)
			}
		}
		return b.applied, nil
	}
	return plan, nil
}

// takeOver adds what is there, and that up does not know of: a state or a
// label that a person made in place of one, and the teams.
func (b *builder) takeOver() {
	known := func(what string, last, found map[string]string) {
		for _, name := range slices.Sorted(maps.Keys(found)) {
			if id := found[name]; last[name] != id {
				b.op(setup.Update, what+name+": taken over", map[string]any{"id": id}, func(context.Context) error { return nil })
			}
		}
	}
	known("state ", b.last.States, b.applied.States)
	known("label group ", b.last.Groups, b.applied.Groups)
	for _, g := range groups {
		known("label "+g+":", b.last.Labels[g], b.applied.Labels[g])
	}
	if !slices.Equal(b.last.Teams, b.applied.Teams) {
		b.op(setup.Update, "keys of teams: "+strings.Join(b.applied.Teams, ", "), map[string]any{"teams": b.applied.Teams}, func(context.Context) error { return nil })
	}
}

// op is a change, and how it is made.
type op struct {
	setup.Change
	do func(ctx context.Context) error
}

// builder builds the plan of a team.
type builder struct {
	*Setup
	team Team
	last tracker.Applied
	// applied is what up gives: the ids of what is there, and once the ops
	// are done, of what they made.
	applied  tracker.Applied
	ops      []op
	notes    []string
	problems setup.Problems
}

func (b *builder) problem(format string, args ...any) {
	b.problems = append(b.problems, fmt.Sprintf(format, args...))
}

func (b *builder) note(format string, args ...any) {
	b.notes = append(b.notes, fmt.Sprintf(format, args...))
}

func (b *builder) op(action, resource string, to map[string]any, do func(ctx context.Context) error) {
	b.ops = append(b.ops, op{Change: setup.Change{Action: action, Resource: resource, To: to}, do: do})
}

// The colors that Linear gives the states of a new team.
var stateColors = map[string]string{"backlog": "#bec2c8", "unstarted": "#e2e2e2", "started": "#f2c94c", "completed": "#5e6ad2", "canceled": "#95a2b3"}

// states finds the states of the file among those of the team.
func (b *builder) states(all []state) {
	want := b.Config.States
	found := make([]*state, len(want))
	taken := map[string]bool{}
	for i, w := range want {
		if n := slices.IndexFunc(all, func(st state) bool { return st.ID == b.last.States[w.Key] }); n >= 0 && !taken[all[n].ID] {
			found[i] = &all[n]
			taken[all[n].ID] = true
		}
	}
	for i, w := range want {
		if found[i] == nil {
			if found[i] = named(all, w, taken); found[i] != nil {
				taken[found[i].ID] = true
			}
		}
	}
	var others []string
	for _, st := range all {
		if !taken[st.ID] {
			others = append(others, st.Name)
		}
	}
	if len(others) > 0 {
		b.note("the team has states that the file does not name, which stay as they are: %s", strings.Join(others, ", "))
	}
	for i, w := range want {
		if st := found[i]; st != nil && st.Type != w.Type {
			b.problem("the state %s of the team is %s, and states[%d] says %s: the type of a state cannot change, so write type: %s, or rename the one in the team",
				st.Name, st.Type, i, w.Type, st.Type)
		}
	}
	if len(b.problems) > 0 {
		return
	}
	at := places(want, found, all)
	var changed []string
	for i, w := range want {
		st := found[i]
		if st == nil {
			to := map[string]any{"teamId": b.team.ID, "name": w.Name, "type": w.Type, "color": cmp.Or(w.Color, stateColors[w.Type]), "position": at[i]}
			changed = append(changed, w.Name)
			b.op(setup.Create, "state "+w.Name, to, func(ctx context.Context) (err error) {
				b.applied.States[w.Key], err = b.createState(ctx, to)
				return err
			})
			continue
		}
		b.applied.States[w.Key] = st.ID
		to, what := map[string]any{}, []string{}
		if st.Name != w.Name {
			if slices.ContainsFunc(all, func(o state) bool { return !taken[o.ID] && strings.EqualFold(o.Name, w.Name) }) {
				b.problem("the state %s is to be named %s, as another state of the team is, which the file does not name: rename that one", st.Name, w.Name)
			}
			to["name"], what = w.Name, append(what, "name "+w.Name)
		}
		if w.Color != "" && !strings.EqualFold(st.Color, w.Color) {
			to["color"], what = w.Color, append(what, "color "+w.Color)
		}
		if p, ok := at[i]; ok {
			to["position"], what = p, append(what, "order")
		}
		if len(to) == 0 {
			continue
		}
		changed = append(changed, w.Name)
		b.op(setup.Update, "state "+st.Name+": "+strings.Join(what, ", "), map[string]any{"id": st.ID, "to": to}, func(ctx context.Context) error {
			return b.updateState(ctx, st.ID, to)
		})
	}
	if b.team.Inherits && len(changed) > 0 {
		b.problem("the team takes its states from its parent team, which lacks these as the file has them: %s; change them there, or give the team states of its own",
			strings.Join(changed, ", "))
	}
}

// named is the state of a team that has the name of one of the file, in any
// case, or nil. One with its type, and its name as it is, comes first.
func named(all []state, w *config.State, taken map[string]bool) *state {
	var best *state
	rank := -1
	for i := range all {
		st := &all[i]
		if taken[st.ID] || !strings.EqualFold(strings.TrimSpace(st.Name), strings.TrimSpace(w.Name)) {
			continue
		}
		r := 0
		if st.Type == w.Type {
			r += 2
		}
		if st.Name == w.Name {
			r++
		}
		if r > rank {
			best, rank = st, r
		}
	}
	return best
}

// places are the positions of the states of the file that are new, or that
// are not in its order, among those of their type that stay where they are.
// Linear orders states within their type.
func places(want []*config.State, found []*state, all []state) map[int]float64 {
	at := map[int]float64{}
	for _, typ := range config.StateTypes {
		var of []int
		for i, w := range want {
			if w.Type == typ {
				of = append(of, i)
			}
		}
		keep := inOrder(of, found)
		for from := 0; from < len(of); {
			if keep[of[from]] {
				from++
				continue
			}
			to := from
			for to < len(of) && !keep[of[to]] {
				to++
			}
			n := float64(to - from)
			for k := range to - from {
				p := float64(k + 1)
				switch {
				case from > 0 && to < len(of):
					lo, hi := found[of[from-1]].Position, found[of[to]].Position
					p = lo + (hi-lo)*p/(n+1)
				case from > 0:
					p += found[of[from-1]].Position
				case to < len(of):
					p += found[of[to]].Position - n - 1
				default:
					// None of the file is there: they come after the others.
					last := -1.0
					for _, st := range all {
						if st.Type == typ {
							last = max(last, st.Position)
						}
					}
					p += last
				}
				at[of[from+k]] = p
			}
			from = to
		}
	}
	return at
}

// inOrder are the most states of the team that are in the order of the file:
// the longest run of positions that go up.
func inOrder(of []int, found []*state) map[int]bool {
	length, before := make([]int, len(of)), make([]int, len(of))
	best := -1
	for k, i := range of {
		before[k] = -1
		if found[i] == nil {
			continue
		}
		length[k] = 1
		for j := range k {
			if f := found[of[j]]; f != nil && f.Position < found[i].Position && length[j]+1 > length[k] {
				length[k], before[k] = length[j]+1, j
			}
		}
		if best < 0 || length[k] > length[best] {
			best = k
		}
	}
	keep := map[int]bool{}
	for k := best; k >= 0; k = before[k] {
		keep[of[k]] = true
	}
	return keep
}

// wanted is a label group that a workspace needs, with its labels.
type wanted struct {
	key, name string
	labels    []string
	about     map[string]labelAbout
}

// labelAbout is how a label that is made looks.
type labelAbout struct{ color, description string }

// groups are the label groups of the file. Those of flow tell a person what
// to do with them.
func (b *builder) groups() []wanted {
	return []wanted{
		{key: tracker.GroupFlow, name: b.Config.Flow.Label, labels: []string{core.FlowRun, core.FlowStopped}, about: map[string]labelAbout{
			"":               {"#5e6ad2", "What OpsTruss Flow does with an issue"},
			core.FlowRun:     {"#4cb782", "OpsTruss Flow works on the issue"},
			core.FlowStopped: {"#eb5757", "OpsTruss Flow waits for a person, who sets run again to go on"},
		}},
		{key: tracker.GroupType, name: "type", labels: slices.Sorted(maps.Keys(b.Config.Types))},
		{key: tracker.GroupProfile, name: "profile", labels: slices.Sorted(maps.Keys(b.Config.Profiles))},
	}
}

// labels finds the labels of the file among those that the team can use. No
// two of these have one name, in any case, whatever groups they are in. So a
// type or a profile is the label of its name wherever that one is, and only
// the labels of flow, of which an issue has one, must be in their group.
func (b *builder) labels(all []*label) {
	for _, g := range b.groups() {
		b.applied.Labels[g.key] = map[string]string{}
		group := b.byID(all, b.last.Groups[g.key])
		ours := group != nil && group.IsGroup
		if !ours {
			if group = b.byName(all, g.name); group != nil && !group.IsGroup {
				group = nil
			}
		}
		var lacks []string
		var back []*label
		for _, name := range g.labels {
			l := b.byID(all, b.last.Labels[g.key][name])
			known := l != nil
			if l == nil {
				l = b.byName(all, name)
			}
			switch {
			case l == nil:
				lacks = append(lacks, name)
				continue
			case l.IsGroup:
				b.problem("the label group %s has the name of %s %s: rename it", l.of(), g.key, name)
				continue
			case l.in(group):
				ours = true
				if !strings.EqualFold(l.Name, name) && l.Team != nil {
					b.rename(all, l, name, "label ")
				}
			case g.key == tracker.GroupFlow && known && l.Team != nil:
				back = append(back, l)
			case g.key == tracker.GroupFlow:
				b.problem("the label %s is not in the group %s, where its name is needed: put it there, or rename it", l.of(), g.name)
			case !known:
				b.note("the %s %s is the label %s, which is not in the group %s: an issue can have it next to another %s", g.key, name, l.of(), g.name, g.key)
			}
			b.applied.Labels[g.key][name] = l.ID
		}
		if !ours && len(lacks)+len(back) == 0 {
			// A group of the name that has nothing to do with the flow.
			continue
		}
		b.group(all, g, group, lacks, back)
	}
}

// group sees to a label group, and to the labels that it lacks: those to make
// in it, and those to put back.
func (b *builder) group(all []*label, g wanted, group *label, lacks []string, back []*label) {
	needs := slices.Clone(lacks)
	for _, l := range back {
		needs = append(needs, l.Name)
	}
	if len(needs) == 0 && group == nil {
		return
	}
	switch {
	case group != nil && group.Team == nil:
		// The workspace is not for the file to change.
		if len(needs) > 0 {
			b.problem("the label group %s lacks %s: make them there", group.of(), strings.Join(needs, ", "))
		}
		if g.key == tracker.GroupFlow && group.GroupType == "multiSelect" {
			b.problem("the label group %s lets an issue have several of its labels: make it single-select", group.of())
		}
		b.applied.Groups[g.key] = group.ID
		return
	case group != nil:
		b.applied.Groups[g.key] = group.ID
		if !strings.EqualFold(group.Name, g.name) {
			b.rename(all, group, g.name, "label group ")
		}
		if group.GroupType == "multiSelect" {
			to := map[string]any{"groupType": "singleSelect"}
			b.op(setup.Update, "label group "+group.Name+": single-select", map[string]any{"id": group.ID, "to": to}, func(ctx context.Context) error {
				return b.updateLabel(ctx, group.ID, to)
			})
		}
		var others []string
		for _, l := range all {
			if l.in(group) && !slices.Contains(slices.Collect(maps.Values(b.applied.Labels[g.key])), l.ID) {
				others = append(others, l.Name)
			}
		}
		if len(others) > 0 {
			b.note("the label group %s has labels that the file does not name, which stay as they are: %s", group.Name, strings.Join(others, ", "))
		}
	default:
		if l := b.byName(all, g.name); l != nil {
			hint := "rename it"
			if g.key == tracker.GroupFlow {
				hint += ", or write another flow.label"
			}
			b.problem("the label %s has the name of the label group %s, which the team needs for %s: %s", l.of(), g.name, strings.Join(needs, ", "), hint)
			return
		}
		to := g.about[""].of(map[string]any{"teamId": b.team.ID, "name": g.name, "isGroup": true, "groupType": "singleSelect"})
		b.op(setup.Create, "label group "+g.name, to, func(ctx context.Context) (err error) {
			b.applied.Groups[g.key], err = b.createLabel(ctx, to)
			return err
		})
	}
	for _, l := range back {
		b.op(setup.Update, "label "+l.Name+": group "+g.name, map[string]any{"id": l.ID, "group": g.name}, func(ctx context.Context) error {
			return b.updateLabel(ctx, l.ID, map[string]any{"parentId": b.applied.Groups[g.key]})
		})
	}
	for _, name := range lacks {
		to := g.about[name].of(map[string]any{"teamId": b.team.ID, "name": name})
		b.op(setup.Create, "label "+g.name+":"+name, map[string]any{"group": g.name, "to": to}, func(ctx context.Context) (err error) {
			in := maps.Clone(to)
			in["parentId"] = b.applied.Groups[g.key]
			b.applied.Labels[g.key][name], err = b.createLabel(ctx, in)
			return err
		})
	}
}

// of adds how a label looks to what it is made of.
func (a labelAbout) of(input map[string]any) map[string]any {
	if a.color != "" {
		input["color"] = a.color
	}
	if a.description != "" {
		input["description"] = a.description
	}
	return input
}

// rename gives a label of the team its name back, or a new one.
func (b *builder) rename(all []*label, l *label, name, what string) {
	if o := b.byName(all, name); o != nil && o.ID != l.ID {
		b.problem("the %s%s is to be named %s, as the label %s is: rename that one", what, l.Name, name, o.of())
		return
	}
	to := map[string]any{"name": name}
	b.op(setup.Update, what+l.Name+": name "+name, map[string]any{"id": l.ID, "to": to}, func(ctx context.Context) error {
		return b.updateLabel(ctx, l.ID, to)
	})
}

func (b *builder) byID(all []*label, id string) *label {
	if n := slices.IndexFunc(all, func(l *label) bool { return l.ID == id }); n >= 0 {
		return all[n]
	}
	return nil
}

// byName is the label that has a name, in any case: that of the team before
// that of the workspace.
func (b *builder) byName(all []*label, name string) *label {
	var found *label
	for _, l := range all {
		if strings.EqualFold(l.Name, name) && (found == nil || found.Team == nil) {
			found = l
		}
	}
	return found
}
