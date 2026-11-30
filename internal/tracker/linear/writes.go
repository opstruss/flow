package linear

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker"
)

const whereQuery = `query Where($issue: String!, $groups: [ID!]!) {
  issue(id: $issue) {
    state { id }
    labels(first: 5, filter: {parent: {id: {in: $groups}}}) { nodes { id } }
  }
}`

const moveMutation = `mutation Move($issue: String!, $state: String!) {
  issueUpdate(id: $issue, input: {stateId: $state}) { success }
}`

const labelMutation = `mutation Label($issue: String!, $add: [String!]!, $remove: [String!]!, $groups: [ID!]!) {
  issueUpdate(id: $issue, input: {addedLabelIds: $add, removedLabelIds: $remove}) {
    success
    issue { labels(first: 5, filter: {parent: {id: {in: $groups}}}) { nodes { id } } }
  }
}`

const updateCommentMutation = `mutation UpdateComment($id: String!, $body: String!) {
  commentUpdate(id: $id, input: {body: $body}) { success }
}`

const createCommentMutation = `mutation CreateComment($id: String!, $issue: String!, $body: String!) {
  commentCreate(input: {id: $id, issueId: $issue, body: $body}) { success }
}`

type labelNodes struct {
	Nodes []struct {
		ID string `json:"id"`
	} `json:"nodes"`
}

func (l labelNodes) has(id string) bool {
	return slices.ContainsFunc(l.Nodes, func(n struct {
		ID string `json:"id"`
	}) bool {
		return n.ID == id
	})
}

// where reads the state of an issue, and its labels of a group.
func (t *Tracker) where(ctx context.Context, issue, group string) (state string, labels labelNodes, err error) {
	var data struct {
		Issue struct {
			State struct {
				ID string `json:"id"`
			} `json:"state"`
			Labels labelNodes `json:"labels"`
		} `json:"issue"`
	}
	err = t.Do(ctx, whereQuery, map[string]any{"issue": issue, "groups": []string{t.Applied.Groups[group]}}, &data)
	return data.Issue.State.ID, data.Issue.Labels, err
}

// Move moves an issue; see tracker.Tracker. Linear has no move that checks
// where the issue is, so the check comes right before it.
func (t *Tracker) Move(ctx context.Context, issue, from, to string) (bool, error) {
	ids := map[string]string{}
	for _, key := range []string{from, to} {
		if ids[key] = t.Applied.States[key]; ids[key] == "" {
			return false, fmt.Errorf("linear: opstruss up applied no state %q", key)
		}
	}
	state, _, err := t.where(ctx, issue, tracker.GroupFlow)
	switch {
	case err != nil:
		return false, err
	case state == ids[to]:
		return true, nil
	case state != ids[from]:
		return false, nil
	}
	var data struct {
		IssueUpdate struct {
			Success bool `json:"success"`
		} `json:"issueUpdate"`
	}
	if err := t.Do(ctx, moveMutation, map[string]any{"issue": issue, "state": ids[to]}, &data); err != nil {
		return false, err
	}
	if !data.IssueUpdate.Success {
		return false, fmt.Errorf("linear: %s did not move to %s", issue, to)
	}
	return true, nil
}

// Stop replaces the label run with stopped; see tracker.Tracker. It reads
// the labels that the issue has then, so that an issue that did not stop is
// not taken for one that a person set run on again.
func (t *Tracker) Stop(ctx context.Context, issue string) error {
	run, stopped := t.Applied.Labels[tracker.GroupFlow][core.FlowRun], t.Applied.Labels[tracker.GroupFlow][core.FlowStopped]
	if run == "" || stopped == "" {
		return errors.New("linear: opstruss up applied no labels run and stopped")
	}
	_, labels, err := t.where(ctx, issue, tracker.GroupFlow)
	if err != nil || !labels.has(run) {
		return err
	}
	return t.label1(ctx, issue, tracker.GroupFlow, stopped, run)
}

// SetType puts the label of a type on an issue; see tracker.Tracker.
func (t *Tracker) SetType(ctx context.Context, issue, typ string) error {
	id := t.Applied.Labels[tracker.GroupType][typ]
	if id == "" {
		return fmt.Errorf("linear: opstruss up applied no label for the type %s", typ)
	}
	_, labels, err := t.where(ctx, issue, tracker.GroupType)
	if err != nil || len(labels.Nodes) > 0 {
		return err
	}
	return t.label1(ctx, issue, tracker.GroupType, id)
}

// label1 makes add the one label of an issue in the group, in place of
// remove, and checks that it is.
func (t *Tracker) label1(ctx context.Context, issue, group, add string, remove ...string) error {
	var data struct {
		IssueUpdate struct {
			Success bool `json:"success"`
			Issue   struct {
				Labels labelNodes `json:"labels"`
			} `json:"issue"`
		} `json:"issueUpdate"`
	}
	if err := t.Do(ctx, labelMutation, map[string]any{"issue": issue, "add": []string{add}, "remove": append([]string{}, remove...),
		"groups": []string{t.Applied.Groups[group]}}, &data); err != nil {
		return err
	}
	if u := data.IssueUpdate; !u.Success || len(u.Issue.Labels.Nodes) != 1 || !u.Issue.Labels.has(add) {
		return fmt.Errorf("linear: the label of %s in the group %s did not change", issue, group)
	}
	return nil
}

// Comment puts a comment on an issue; see tracker.Tracker. It is updated
// first, since most are there: the API does not say in a way to rely on
// that one is not.
func (t *Tracker) Comment(ctx context.Context, issue, id, body string) error {
	var data struct {
		CommentUpdate struct {
			Success bool `json:"success"`
		} `json:"commentUpdate"`
		CommentCreate struct {
			Success bool `json:"success"`
		} `json:"commentCreate"`
	}
	err := t.Do(ctx, updateCommentMutation, map[string]any{"id": id, "body": body}, &data)
	var le *Error
	switch {
	case err == nil && data.CommentUpdate.Success:
		return nil
	case err != nil && (!errors.As(err, &le) || errors.Is(err, ErrRateLimited)):
		return err
	}
	if cerr := t.Do(ctx, createCommentMutation, map[string]any{"id": id, "issue": issue, "body": body}, &data); cerr != nil {
		return errors.Join(cerr, err)
	}
	if !data.CommentCreate.Success {
		return fmt.Errorf("linear: the comment on %s was not made", issue)
	}
	return nil
}
