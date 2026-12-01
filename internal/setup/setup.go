// Package setup is what the setup units of the component have in common: a
// plan, which opstruss plan shows, and which opstruss up applies.
package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"strings"
)

// The actions of changes, as OpsTruss knows them.
const (
	Create = "create"
	Update = "update"
)

// Change is one change that up makes.
type Change struct {
	// Action is Create or Update.
	Action string
	// Resource is what it changes, as state Planning.
	Resource string
	// To is what it becomes, for the digest of the plan.
	To any
}

func (c Change) String() string { return c.Action + " " + c.Resource }

// Plan is what up of a unit changes, as it found things.
type Plan struct {
	Changes []Change
	// Notes tell a person what up leaves as it is.
	Notes []string
	// Apply makes the changes, each of which it tells first, and gives the
	// outputs of the unit.
	Apply func(ctx context.Context, tell func(Change)) (any, error)
}

// Digest is the digest of the changes: the same for the same changes of the
// same things, so that up can tell whether it makes those that were planned.
func (p *Plan) Digest() (string, error) {
	type change struct {
		Action   string `json:"action"`
		Resource string `json:"resource"`
		To       any    `json:"to"`
	}
	changes := make([]change, len(p.Changes))
	for i, c := range p.Changes {
		changes[i] = change(c)
	}
	b, err := json.Marshal(changes, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// Problems is why something cannot be set up as the file says, each with
// what a person can do.
type Problems []string

func (p Problems) Error() string {
	if len(p) == 1 {
		return p[0]
	}
	return "\n- " + strings.Join(p, "\n- ")
}
