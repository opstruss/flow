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
	// Groups maps flow, type, and profile to the id of the label group.
	Groups map[string]string `json:"groups"`
	// Labels maps flow, type, and profile to the ids of the labels of the
	// group, by their names in the file: run and stopped, and the names of
	// types and profiles.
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
