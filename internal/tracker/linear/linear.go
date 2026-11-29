// Package linear is the tracker Linear, through its GraphQL API.
package linear

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/core"
)

// API is the GraphQL endpoint of Linear.
const API = "https://api.linear.app/graphql"

// Client calls the API of Linear with one credential.
type Client struct {
	// URL is API, or a fake of it in tests.
	URL string
	// Key is an API key, sent as it is, or an OAuth token, sent as Bearer
	// when Bearer is true.
	Key    string
	Bearer bool
	HTTP   *http.Client
}

// Error is an answer of the API with errors.
type Error struct {
	Status int
	// Code is extensions.code of the first error, as RATELIMITED.
	Code     string
	Messages []string
}

func (e *Error) Error() string {
	msg := strings.Join(e.Messages, "; ")
	if e.Code != "" {
		return fmt.Sprintf("linear: %s: %s", e.Code, msg)
	}
	return "linear: " + msg
}

// ErrRateLimited is the error of a call that the quota of the key refused.
var ErrRateLimited = errors.New("linear: the rate limit of the key is used up")

// Is makes errors.Is(err, ErrRateLimited) true for RATELIMITED.
func (e *Error) Is(target error) bool { return target == ErrRateLimited && e.Code == "RATELIMITED" }

// Do runs a query or mutation, and decodes its data into out.
func (c *Client) Do(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	url := c.URL
	if url == "" {
		url = API
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	auth := c.Key
	if c.Bearer {
		auth = "Bearer " + c.Key
	}
	req.Header.Set("Authorization", auth)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	var answer struct {
		Data   jsontext.Value `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return &Error{Status: resp.StatusCode, Messages: []string{fmt.Sprintf("HTTP %d: %.200s", resp.StatusCode, raw)}}
	}
	if len(answer.Errors) > 0 || resp.StatusCode != http.StatusOK {
		e := &Error{Status: resp.StatusCode}
		for _, ge := range answer.Errors {
			e.Messages = append(e.Messages, ge.Message)
			if e.Code == "" {
				e.Code = ge.Extensions.Code
			}
		}
		if len(e.Messages) == 0 {
			e.Messages = []string{fmt.Sprintf("HTTP %d", resp.StatusCode)}
		}
		return e
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer.Data, out)
}

// Team is what reading the issues of a team needs from the unit tracker:
// the ids that it applied.
type Team struct {
	Key string
	// States maps the key of each state in states to its id in Linear.
	States map[string]string
	// Run is the id of the label run of the group flow.
	Run string
	// Flow is the name of the label group of flow.
	Flow string
}

const issuesQuery = `query Issues($team: String!, $run: ID!, $numbers: [Float!]!, $after: String) {
  issues(first: 100, after: $after, filter: {team: {key: {eq: $team}},
      or: [{labels: {some: {id: {eq: $run}}}}, {number: {in: $numbers}}]}) {
    nodes {
      identifier priority archivedAt
      team { key }
      state { id type }
      labels { nodes { name parent { name } } }
      inverseRelations(first: 50) { nodes { type issue { identifier state { type } } } }
    }
    pageInfo { hasNextPage endCursor }
  }
}`

// Issues reads, in one query and its pages, the issues of the team with
// the label run, and the issues of the team with the keys given, as for
// claims and folders. An issue that the answer lacks is gone, or in
// another team.
func (c *Client) Issues(ctx context.Context, t Team, keys []string) ([]core.Issue, error) {
	numbers := []float64{}
	for _, k := range keys {
		team, num, ok := strings.Cut(k, "-")
		if n, err := strconv.Atoi(num); ok && err == nil && team == t.Key {
			numbers = append(numbers, float64(n))
		}
	}
	byID := map[string]string{}
	for key, id := range t.States {
		byID[id] = key
	}
	var out []core.Issue
	var after any
	for {
		var data struct {
			Issues struct {
				Nodes []struct {
					Identifier string  `json:"identifier"`
					Priority   int     `json:"priority"`
					ArchivedAt *string `json:"archivedAt"`
					Team       struct {
						Key string `json:"key"`
					} `json:"team"`
					State struct {
						ID   string `json:"id"`
						Type string `json:"type"`
					} `json:"state"`
					Labels struct {
						Nodes []struct {
							Name   string `json:"name"`
							Parent *struct {
								Name string `json:"name"`
							} `json:"parent"`
						} `json:"nodes"`
					} `json:"labels"`
					InverseRelations struct {
						Nodes []struct {
							Type  string `json:"type"`
							Issue struct {
								Identifier string `json:"identifier"`
								State      struct {
									Type string `json:"type"`
								} `json:"state"`
							} `json:"issue"`
						} `json:"nodes"`
					} `json:"inverseRelations"`
				} `json:"nodes"`
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
			} `json:"issues"`
		}
		vars := map[string]any{"team": t.Key, "run": t.Run, "numbers": numbers, "after": after}
		if err := c.Do(ctx, issuesQuery, vars, &data); err != nil {
			return nil, err
		}
		for _, n := range data.Issues.Nodes {
			is := core.Issue{Key: n.Identifier, Team: n.Team.Key, State: byID[n.State.ID], StateType: n.State.Type,
				Flow: core.FlowOff, Priority: n.Priority, Gone: n.ArchivedAt != nil}
			for _, l := range n.Labels.Nodes {
				if l.Parent == nil {
					continue
				}
				switch l.Parent.Name {
				case t.Flow:
					if l.Name == core.FlowRun || l.Name == core.FlowStopped {
						is.Flow = l.Name
					}
				case "type":
					is.Type = l.Name
				case "profile":
					is.Profile = l.Name
				}
			}
			for _, r := range n.InverseRelations.Nodes {
				if st := r.Issue.State.Type; r.Type == "blocks" && st != "completed" && st != "canceled" {
					is.BlockedBy = append(is.BlockedBy, r.Issue.Identifier)
				}
			}
			sort.Strings(is.BlockedBy)
			out = append(out, is)
		}
		if !data.Issues.PageInfo.HasNextPage {
			break
		}
		after = data.Issues.PageInfo.EndCursor
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}
