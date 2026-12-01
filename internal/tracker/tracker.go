// Package tracker is the contract of a tracker: it reads and writes the
// issues of the workspace, as the model of issues, with the ids that the
// unit tracker applied.
package tracker

import (
	"context"
	"errors"
	"time"

	"github.com/opstruss/flow/internal/core"
)

// Tracker reads and writes the issues of a workspace.
type Tracker interface {
	// Issues reads the issues of the workspace that take part in the flow,
	// as by the label run, and those of its team with the keys given, as
	// for claims and folders. It leaves out an issue that was deleted or
	// archived, or that is in another team now.
	Issues(ctx context.Context, keys []string) ([]core.Issue, error)
	// Read reads one issue of the team whole.
	Read(ctx context.Context, issue string) (core.Full, error)
	// Board reads the open issues of the workspace.
	Board(ctx context.Context) ([]core.BoardIssue, error)
	// Move moves an issue from the state with the key from in states to
	// the state with the key to, and gives false, without an error, when it
	// is in neither: a person moved it.
	Move(ctx context.Context, issue, from, to string) (bool, error)
	// Stop replaces the label run of an issue with stopped, and leaves an
	// issue without the label run as it is.
	Stop(ctx context.Context, issue string) error
	// SetType puts the label of a type on an issue that has none of the
	// group type, and leaves another one as it is.
	SetType(ctx context.Context, issue, typ string) error
	// Comment makes the comment with the id on an issue, or gives it the
	// body when it is there.
	Comment(ctx context.Context, issue, id, body string) error
}

// Applied is what the unit tracker gives: the ids of what opstruss up made
// or found in the tracker.
type Applied struct {
	// Digest is the digest of the part of the file that it applied.
	Digest string `json:"digest"`
	// Team is the id of the team.
	Team string `json:"team"`
	// States maps the key of each state in states to its id.
	States map[string]string `json:"states"`
	// Groups maps flow, type, and profile to the id of the label group, when
	// there is one.
	Groups map[string]string `json:"groups"`
	// Labels maps flow, type, and profile to the ids of labels, by their
	// names in the file: run and stopped, which are in their group, and the
	// names of types and profiles, which may be elsewhere.
	Labels map[string]map[string]string `json:"labels"`
	// Teams are the keys of every team of the tracker.
	Teams []string `json:"teams"`
}

// The label groups of Applied.
const (
	GroupFlow    = "flow"
	GroupType    = "type"
	GroupProfile = "profile"
)

// RetryAfter gives how long the tracker asked to wait, when err is a call
// that its quota refused.
func RetryAfter(err error) (time.Duration, bool) {
	var r interface{ RetryAfter() (time.Duration, bool) }
	if errors.As(err, &r) {
		return r.RetryAfter()
	}
	return 0, false
}
