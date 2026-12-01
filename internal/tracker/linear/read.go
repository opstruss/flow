package linear

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker"
)

const issueQuery = `query Issue($issue: String!, $labels: IssueLabelFilter!, $after: String) {
  issue(id: $issue) {
    identifier title description url priority
    team { id }
    project { name }
    state { id type }
    labels(first: 10, filter: $labels) { nodes { id name parent { id } } }
    comments(first: 50, after: $after) {
      nodes { id body createdAt user { name } botActor { name } parent { id } }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

const boardQuery = `query Board($team: String!, $filter: IssueFilter!, $labels: IssueLabelFilter!, $after: String) {
  team(id: $team) {
    issues(first: 50, after: $after, filter: $filter) {
      nodes {
        identifier title
        state { id }
        labels(first: 2, filter: $labels) { nodes { id name parent { id } } }
        inverseRelations(first: 10) { nodes { type issue { identifier state { type } } } }
      }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

// BoardMost bounds the issues of a board, the newest first.
const BoardMost = 200

type groupLabels struct {
	Nodes []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Parent struct {
			ID string `json:"id"`
		} `json:"parent"`
	} `json:"nodes"`
}

// groups are the groups of labels that the flow reads.
var groups = []string{tracker.GroupFlow, tracker.GroupType, tracker.GroupProfile}

// labelFilter is the filter of the labels of the groups: those that the file
// names, wherever they are, and the others in their label groups.
func (t *Tracker) labelFilter(groups ...string) map[string]any {
	ids, parents := []string{}, []string{}
	for _, g := range groups {
		ids = append(ids, slices.Collect(maps.Values(t.Applied.Labels[g]))...)
		if id := t.Applied.Groups[g]; id != "" {
			parents = append(parents, id)
		}
	}
	slices.Sort(ids)
	return map[string]any{"or": []any{
		map[string]any{"id": map[string]any{"in": ids}},
		map[string]any{"parent": map[string]any{"id": map[string]any{"in": parents}}},
	}}
}

// named is the group of a label, and its name there: that of the file, or
// that of a label in the label group that the file does not name.
func (t *Tracker) named(id, name, parent string) (group, as string) {
	for _, g := range groups {
		for n, lid := range t.Applied.Labels[g] {
			if lid == id {
				return g, n
			}
		}
	}
	for _, g := range groups {
		if gid := t.Applied.Groups[g]; gid != "" && gid == parent {
			return g, name
		}
	}
	return "", ""
}

// label sets what the labels of an issue say. Linear takes one label of a
// label group, but a type or a profile may be a label outside of it.
func (t *Tracker) label(is *core.Issue, labels groupLabels) {
	is.Flow = core.FlowOff
	has := map[string][]string{}
	for _, l := range labels.Nodes {
		group, name := t.named(l.ID, l.Name, l.Parent.ID)
		has[group] = append(has[group], name)
	}
	for _, name := range has[tracker.GroupFlow] {
		if name == core.FlowRun || name == core.FlowStopped {
			is.Flow = name
		}
	}
	is.Type = one(is, "types", has[tracker.GroupType])
	is.Profile = one(is, "profiles", has[tracker.GroupProfile])
}

// one is the one name that an issue has, or the first of several, which are
// not clear.
func one(is *core.Issue, what string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	if len(names) > 1 && is.Unclear == "" {
		is.Unclear = fmt.Sprintf("the issue has the %s %s, and takes one", what, strings.Join(names, " and "))
	}
	return names[0]
}

// stateKey is the key in states of the state with the id, or "".
func (t *Tracker) stateKey(id string) string {
	for key, sid := range t.Applied.States {
		if sid == id {
			return key
		}
	}
	return ""
}

// Read reads an issue whole; see tracker.Tracker.
func (t *Tracker) Read(ctx context.Context, issue string) (core.Full, error) {
	var full core.Full
	var after any
	for {
		var data struct {
			Issue struct {
				Identifier  string `json:"identifier"`
				Title       string `json:"title"`
				Description string `json:"description"`
				URL         string `json:"url"`
				Priority    int    `json:"priority"`
				Team        struct {
					ID string `json:"id"`
				} `json:"team"`
				Project struct {
					Name string `json:"name"`
				} `json:"project"`
				State struct {
					ID   string `json:"id"`
					Type string `json:"type"`
				} `json:"state"`
				Labels   groupLabels `json:"labels"`
				Comments struct {
					Nodes []struct {
						ID        string    `json:"id"`
						Body      string    `json:"body"`
						CreatedAt time.Time `json:"createdAt"`
						User      struct {
							Name string `json:"name"`
						} `json:"user"`
						BotActor struct {
							Name string `json:"name"`
						} `json:"botActor"`
						Parent struct {
							ID string `json:"id"`
						} `json:"parent"`
					} `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"comments"`
			} `json:"issue"`
		}
		if err := t.Do(ctx, issueQuery, map[string]any{"issue": issue, "labels": t.labelFilter(groups...), "after": after}, &data); err != nil {
			return full, err
		}
		n := data.Issue
		if n.Identifier != issue || n.Team.ID != t.Applied.Team {
			return full, fmt.Errorf("linear: %s is %s of another team now", issue, n.Identifier)
		}
		full.Issue = core.Issue{Key: n.Identifier, State: t.stateKey(n.State.ID), StateType: n.State.Type, Priority: n.Priority,
			Outside: t.Project != "" && n.Project.Name != t.Project}
		t.label(&full.Issue, n.Labels)
		full.Title, full.Body, full.URL = n.Title, n.Description, n.URL
		for _, c := range n.Comments.Nodes {
			full.Comments = append(full.Comments, core.Comment{ID: c.ID, Author: cmp.Or(c.User.Name, c.BotActor.Name), Body: c.Body, At: c.CreatedAt, Reply: c.Parent.ID})
		}
		if after = n.Comments.PageInfo.next(); after == nil {
			break
		}
	}
	slices.SortStableFunc(full.Comments, func(a, b core.Comment) int { return a.At.Compare(b.At) })
	return full, nil
}

// Board reads the open issues of the workspace; see tracker.Tracker.
func (t *Tracker) Board(ctx context.Context) ([]core.BoardIssue, error) {
	filter := map[string]any{"state": map[string]any{"type": map[string]any{"nin": []string{"completed", "canceled"}}}}
	if t.Project != "" {
		filter["project"] = map[string]any{"name": map[string]any{"eq": t.Project}}
	}
	var out []core.BoardIssue
	var after any
	for len(out) < BoardMost {
		var data struct {
			Team struct {
				Issues struct {
					Nodes []struct {
						Identifier string `json:"identifier"`
						Title      string `json:"title"`
						State      struct {
							ID string `json:"id"`
						} `json:"state"`
						Labels           groupLabels `json:"labels"`
						InverseRelations relations   `json:"inverseRelations"`
					} `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"issues"`
			} `json:"team"`
		}
		vars := map[string]any{"team": t.Applied.Team, "filter": filter, "labels": t.labelFilter(tracker.GroupFlow), "after": after}
		if err := t.Do(ctx, boardQuery, vars, &data); err != nil {
			return nil, err
		}
		for _, n := range data.Team.Issues.Nodes {
			is := core.Issue{}
			t.label(&is, n.Labels)
			out = append(out, core.BoardIssue{Key: n.Identifier, Title: n.Title, State: t.stateKey(n.State.ID), Flow: is.Flow, BlockedBy: n.InverseRelations.blockers()})
		}
		if after = data.Team.Issues.PageInfo.next(); after == nil {
			break
		}
	}
	slices.SortFunc(out, func(a, b core.BoardIssue) int { return core.CompareKeys(a.Key, b.Key) })
	return out, nil
}
