package linear

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker"
)

// Tracker is the team of a workspace in Linear.
type Tracker struct {
	Client
	// Key is the key of the team, as ENG.
	Key string
	// Project is the name of the project that the workspace works on, or
	// "" for the whole team.
	Project string
	// Applied are the ids that the unit tracker gives.
	Applied tracker.Applied
}

var _ tracker.Tracker = (*Tracker)(nil)

// Linear refuses a query above 10,000 points, whatever it finds: an object
// is a point, a field a tenth, and a connection multiplies what it holds
// by first. So each page is small, and the few issues with more relations
// than a page read the rest on their own.
const issuesQuery = `query Issues($team: String!, $filter: IssueFilter!, $groups: [ID!]!, $after: String) {
  team(id: $team) {
    key
    issues(first: 50, after: $after, filter: $filter) {
      nodes {
        identifier priority
        project { name }
        state { id type }
        labels(first: 5, filter: {parent: {id: {in: $groups}}}) { nodes { name parent { id } } }
        inverseRelations(first: 10) {
          nodes { type issue { identifier state { type } } }
          pageInfo { hasNextPage endCursor }
        }
      }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

const relationsQuery = `query Relations($issue: String!, $after: String) {
  issue(id: $issue) {
    inverseRelations(first: 50, after: $after) {
      nodes { type issue { identifier state { type } } }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// next is the cursor of the next page, or nil when there is none.
func (p pageInfo) next() any {
	if !p.HasNextPage || p.EndCursor == "" {
		return nil
	}
	return p.EndCursor
}

type relations struct {
	Nodes []struct {
		Type  string `json:"type"`
		Issue struct {
			Identifier string `json:"identifier"`
			State      struct {
				Type string `json:"type"`
			} `json:"state"`
		} `json:"issue"`
	} `json:"nodes"`
	PageInfo pageInfo `json:"pageInfo"`
}

// blockers are the issues among the relations that block and are not done.
func (r relations) blockers() []string {
	var keys []string
	for _, n := range r.Nodes {
		if st := n.Issue.State.Type; n.Type == "blocks" && st != "completed" && st != "canceled" {
			keys = append(keys, n.Issue.Identifier)
		}
	}
	return keys
}

// filter is the filter of the issues to read: those with the label run, in
// the project when the workspace has one, and those with the keys of the
// team among keys.
func (t *Tracker) filter(keys []string) map[string]any {
	run := map[string]any{"labels": map[string]any{"some": map[string]any{
		"id": map[string]any{"eq": t.Applied.Labels[tracker.GroupFlow][core.FlowRun]}}}}
	if t.Project != "" {
		run["project"] = map[string]any{"name": map[string]any{"eq": t.Project}}
	}
	either := []any{run}
	var numbers []int
	for _, k := range keys {
		team, num, _ := strings.Cut(k, "-")
		if n, err := strconv.Atoi(num); err == nil && team == t.Key {
			numbers = append(numbers, n)
		}
	}
	if len(numbers) > 0 {
		slices.Sort(numbers)
		either = append(either, map[string]any{"number": map[string]any{"in": slices.Compact(numbers)}})
	}
	return map[string]any{"or": either}
}

// Issues reads the issues of the team with the label run, and those with
// the keys given; see tracker.Tracker. A team that the credential does not
// see is an error rather than a team without issues.
func (t *Tracker) Issues(ctx context.Context, keys []string) ([]core.Issue, error) {
	states := map[string]string{}
	for key, id := range t.Applied.States {
		states[id] = key
	}
	groups := []string{}
	names := map[string]string{}
	for _, g := range []string{tracker.GroupFlow, tracker.GroupType, tracker.GroupProfile} {
		if id := t.Applied.Groups[g]; id != "" {
			groups = append(groups, id)
			names[id] = g
		}
	}
	var out []core.Issue
	vars := map[string]any{"team": t.Applied.Team, "filter": t.filter(keys), "groups": groups, "after": nil}
	for {
		var data struct {
			Team struct {
				Key    string `json:"key"`
				Issues struct {
					Nodes []struct {
						Identifier string `json:"identifier"`
						Priority   int    `json:"priority"`
						Project    struct {
							Name string `json:"name"`
						} `json:"project"`
						State struct {
							ID   string `json:"id"`
							Type string `json:"type"`
						} `json:"state"`
						Labels struct {
							Nodes []struct {
								Name   string `json:"name"`
								Parent struct {
									ID string `json:"id"`
								} `json:"parent"`
							} `json:"nodes"`
						} `json:"labels"`
						InverseRelations relations `json:"inverseRelations"`
					} `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"issues"`
			} `json:"team"`
		}
		if err := t.Do(ctx, issuesQuery, vars, &data); err != nil {
			return nil, err
		}
		if data.Team.Key != t.Key {
			return nil, fmt.Errorf("linear: the team that opstruss up applied has the key %s now, and tracker.team is %s", data.Team.Key, t.Key)
		}
		for _, n := range data.Team.Issues.Nodes {
			is := core.Issue{Key: n.Identifier, State: states[n.State.ID], StateType: n.State.Type, Flow: core.FlowOff,
				Priority: n.Priority, BlockedBy: n.InverseRelations.blockers(),
				Outside: t.Project != "" && n.Project.Name != t.Project}
			for _, l := range n.Labels.Nodes {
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
			for after := n.InverseRelations.PageInfo.next(); after != nil; {
				var more struct {
					Issue struct {
						InverseRelations relations `json:"inverseRelations"`
					} `json:"issue"`
				}
				if err := t.Do(ctx, relationsQuery, map[string]any{"issue": n.Identifier, "after": after}, &more); err != nil {
					return nil, err
				}
				is.BlockedBy = append(is.BlockedBy, more.Issue.InverseRelations.blockers()...)
				after = more.Issue.InverseRelations.PageInfo.next()
			}
			slices.SortFunc(is.BlockedBy, core.CompareKeys)
			out = append(out, is)
		}
		if vars["after"] = data.Team.Issues.PageInfo.next(); vars["after"] == nil {
			break
		}
	}
	slices.SortFunc(out, func(a, b core.Issue) int { return core.CompareKeys(a.Key, b.Key) })
	return out, nil
}
