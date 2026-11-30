package linear

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker"
)

const issueQuery = `query Issue($issue: String!, $groups: [ID!]!, $after: String) {
  issue(id: $issue) {
    identifier title description url priority
    team { id }
    project { name }
    state { id type }
    labels(first: 5, filter: {parent: {id: {in: $groups}}}) { nodes { name parent { id } } }
    comments(first: 50, after: $after) {
      nodes { id body createdAt user { name } botActor { name } parent { id } }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

const boardQuery = `query Board($team: String!, $filter: IssueFilter!, $groups: [ID!]!, $after: String) {
  team(id: $team) {
    issues(first: 50, after: $after, filter: $filter) {
      nodes {
        identifier title
        state { id }
        labels(first: 2, filter: {parent: {id: {in: $groups}}}) { nodes { name parent { id } } }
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
		Name   string `json:"name"`
		Parent struct {
			ID string `json:"id"`
		} `json:"parent"`
	} `json:"nodes"`
}

// groups are the ids of the label groups, and what each one is.
func (t *Tracker) groups() (ids []string, names map[string]string) {
	ids, names = []string{}, map[string]string{}
	for _, g := range []string{tracker.GroupFlow, tracker.GroupType, tracker.GroupProfile} {
		if id := t.Applied.Groups[g]; id != "" {
			ids = append(ids, id)
			names[id] = g
		}
	}
	return ids, names
}

// label sets what the labels of an issue say.
func (t *Tracker) label(is *core.Issue, labels groupLabels) {
	_, names := t.groups()
	is.Flow = core.FlowOff
	for _, l := range labels.Nodes {
		switch names[l.Parent.ID] {
		case tracker.GroupFlow:
			if l.Name == core.FlowRun || l.Name == core.FlowStopped {
				is.Flow = l.Name
			}
		case tracker.GroupType:
			is.Type = l.Name
		case tracker.GroupProfile:
			is.Profile = l.Name
		}
	}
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
	groups, _ := t.groups()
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
		if err := t.Do(ctx, issueQuery, map[string]any{"issue": issue, "groups": groups, "after": after}, &data); err != nil {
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
		vars := map[string]any{"team": t.Applied.Team, "filter": filter, "groups": []string{t.Applied.Groups[tracker.GroupFlow]}, "after": after}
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
