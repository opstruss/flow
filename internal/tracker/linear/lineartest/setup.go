package lineartest

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The operations that set a team up.
func init() {
	maps.Copy(handlers, map[string]func(d *Data, vars map[string]any) (any, error){
		"Viewer": func(*Data, map[string]any) (any, error) {
			return map[string]any{"viewer": map[string]any{"displayName": "owner"}}, nil
		},
		"Teams": func(d *Data, vars map[string]any) (any, error) {
			var all []any
			for _, t := range append([]Team{d.Team}, d.Teams...) {
				all = append(all, map[string]any{"id": t.ID, "key": t.Key, "inheritWorkflowStatuses": t.Inherits})
			}
			return map[string]any{"teams": page(all, vars["after"], 100)}, nil
		},
		"Projects": func(d *Data, vars map[string]any) (any, error) {
			if err := d.team(vars["team"]); err != nil {
				return nil, err
			}
			nodes := []any{}
			for _, p := range d.Projects {
				if p == vars["name"] {
					nodes = append(nodes, map[string]any{"id": "project-" + p})
				}
			}
			return map[string]any{"team": map[string]any{"projects": map[string]any{"nodes": nodes}}}, nil
		},
		"States": func(d *Data, vars map[string]any) (any, error) {
			if err := d.team(vars["team"]); err != nil {
				return nil, err
			}
			var all []any
			for _, st := range d.States {
				all = append(all, map[string]any{"id": st.ID, "name": st.Name, "type": st.Type, "color": st.Color, "position": st.Position})
			}
			return map[string]any{"team": map[string]any{"states": page(all, vars["after"], 100)}}, nil
		},
		"Labels": func(d *Data, vars map[string]any) (any, error) {
			var all []any
			add := func(l Label, group bool) {
				if !d.matchesLabel(l, vars["filter"]) {
					return
				}
				n := map[string]any{"id": l.ID, "name": l.Name, "isGroup": group, "groupType": nil, "parent": ref(l.Group), "team": ref(d.Team.ID)}
				if l.Workspace {
					n["team"] = nil
				}
				if group {
					n["groupType"] = "singleSelect"
					if l.Multi {
						n["groupType"] = "multiSelect"
					}
				}
				all = append(all, n)
			}
			for _, l := range d.Labels {
				add(l, false)
			}
			for _, g := range d.Groups {
				add(g, true)
			}
			return map[string]any{"issueLabels": page(all, vars["after"], 100)}, nil
		},
		"CreateState": func(d *Data, vars map[string]any) (any, error) {
			var in stateInput
			if err := decode(vars["input"], &in); err != nil {
				return nil, err
			}
			if err := d.team(in.Team); err != nil {
				return nil, err
			}
			switch {
			case in.Name == "" || in.Color == "":
				return nil, fmt.Errorf("a state has a name and a color")
			case !slices.Contains([]string{"backlog", "unstarted", "started", "completed", "canceled"}, in.Type):
				return nil, fmt.Errorf("no state of the type %q can be made", in.Type)
			}
			st := State{ID: d.id("state"), Type: in.Type, Position: float64(1000 + len(d.States))}
			if err := d.setState(&st, in); err != nil {
				return nil, err
			}
			d.States = append(d.States, st)
			return map[string]any{"workflowStateCreate": map[string]any{"success": true, "workflowState": ref(st.ID)}}, nil
		},
		"UpdateState": func(d *Data, vars map[string]any) (any, error) {
			var in stateInput
			if err := decode(vars["input"], &in); err != nil {
				return nil, err
			}
			i := slices.IndexFunc(d.States, func(st State) bool { return st.ID == vars["id"] })
			switch {
			case i < 0:
				return nil, fmt.Errorf("no state %v", vars["id"])
			case in.Type != "" || in.Team != "":
				return nil, fmt.Errorf("a state keeps its type and its team")
			case d.States[i].Type == "triage" || d.States[i].Type == "duplicate":
				return nil, fmt.Errorf("the state %s is reserved", d.States[i].Name)
			}
			st := d.States[i]
			if err := d.setState(&st, in); err != nil {
				return nil, err
			}
			d.States[i] = st
			return map[string]any{"workflowStateUpdate": map[string]any{"success": true}}, nil
		},
		"CreateLabel": func(d *Data, vars map[string]any) (any, error) {
			var in labelInput
			if err := decode(vars["input"], &in); err != nil {
				return nil, err
			}
			if err := d.team(in.Team); err != nil {
				return nil, err
			}
			l := Label{ID: d.id("label"), Multi: in.GroupType == "multiSelect"}
			if err := d.setLabel(&l, in); err != nil {
				return nil, err
			}
			if in.IsGroup {
				d.Groups = append(d.Groups, l)
			} else {
				d.Labels = append(d.Labels, l)
			}
			return map[string]any{"issueLabelCreate": map[string]any{"success": true, "issueLabel": ref(l.ID)}}, nil
		},
		"UpdateLabel": func(d *Data, vars map[string]any) (any, error) {
			var in labelInput
			if err := decode(vars["input"], &in); err != nil {
				return nil, err
			}
			for _, list := range []*[]Label{&d.Groups, &d.Labels} {
				for i, l := range *list {
					if l.ID != vars["id"] {
						continue
					}
					if l.Workspace {
						return nil, fmt.Errorf("no permission to manage the labels of the workspace")
					}
					if in.GroupType != "" {
						l.Multi = in.GroupType == "multiSelect"
					}
					if err := d.setLabel(&l, in); err != nil {
						return nil, err
					}
					(*list)[i] = l
					return map[string]any{"issueLabelUpdate": map[string]any{"success": true}}, nil
				}
			}
			return nil, fmt.Errorf("no label %v", vars["id"])
		},
	})
}

type stateInput struct {
	Team     string   `json:"teamId"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Color    string   `json:"color"`
	Position *float64 `json:"position"`
}

type labelInput struct {
	Team        string `json:"teamId"`
	Name        string `json:"name"`
	Parent      string `json:"parentId"`
	IsGroup     bool   `json:"isGroup"`
	GroupType   string `json:"groupType"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

// decode reads an input, and refuses what it does not know.
func decode(v, to any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to, json.RejectUnknownMembers(true))
}

// id makes an id.
func (d *Data) id(what string) string {
	d.Last++
	return fmt.Sprintf("%s-new-%d", what, d.Last)
}

// ref is an object of which only the id is read, or null for none.
func ref(id string) any {
	if id == "" {
		return nil
	}
	return map[string]any{"id": id}
}

// team refuses a team that is not the one of the fake.
func (d *Data) team(id any) error {
	if id != d.Team.ID {
		return fmt.Errorf("no team %v", id)
	}
	return nil
}

// setState changes a state. Two states of a team do not have one position.
func (d *Data) setState(st *State, in stateInput) error {
	if d.Team.Inherits {
		return fmt.Errorf("inherited workflows cannot be edited directly")
	}
	if in.Name != "" {
		for _, o := range d.States {
			if o.ID != st.ID && strings.EqualFold(o.Name, in.Name) {
				return fmt.Errorf("the team has a state %s", o.Name)
			}
		}
		st.Name = in.Name
	}
	if in.Color != "" {
		st.Color = in.Color
	}
	if in.Position != nil {
		st.Position = *in.Position
	}
	for slices.ContainsFunc(d.States, func(o State) bool { return o.ID != st.ID && o.Type == st.Type && o.Position == st.Position }) {
		st.Position += 0.25
	}
	return nil
}

// setLabel changes a label. The labels that a team can use have one name
// each, in any case, whatever groups they are in.
func (d *Data) setLabel(l *Label, in labelInput) error {
	if in.Name != "" {
		for _, o := range slices.Concat(d.Groups, d.Labels) {
			if o.ID != l.ID && strings.EqualFold(o.Name, in.Name) {
				return fmt.Errorf("the label %q already exists in team", in.Name)
			}
		}
		l.Name = in.Name
	}
	if in.Parent != "" {
		i := slices.IndexFunc(d.Groups, func(g Label) bool { return g.ID == in.Parent })
		switch {
		case i < 0:
			return fmt.Errorf("no label group %s", in.Parent)
		case d.Groups[i].Workspace:
			return fmt.Errorf("a label of a team is not in a label group of the workspace")
		}
		l.Group = in.Parent
	}
	if in.Color != "" {
		l.Color = in.Color
	}
	if in.Description != "" {
		l.Description = in.Description
	}
	return nil
}
