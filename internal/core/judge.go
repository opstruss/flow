package core

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
)

// Post is a comment to put on an issue: the message with its variables.
type Post struct {
	ID      string            `json:"id"`
	Message string            `json:"message"`
	Vars    map[string]string `json:"vars"`
}

// Note is a comment about one thing that happened in a stage.
func Note(issue, purpose, stage, text string) Post {
	return Post{ID: CommentID(issue, purpose), Message: "note", Vars: map[string]string{"stage": stage, "text": text}}
}

// Judgement is where a stage leaves its issue.
type Judgement struct {
	// Stop is why the issue stops, or "" when it goes on.
	Stop string
	// KeepWorker is true when the worker waits for the answer of a person.
	KeepWorker bool
	// To is the state that the issue goes to, with the comments that it
	// gets, and the type that it gets, or "".
	To    string
	Posts []Post
	Type  string
	// Record is what the issue keeps from here on.
	Record Record
}

// Judge decides where a stage leaves its issue, from its claim and its
// result. resolved is true for a merge whose agent resolved a conflict, which
// is reviewed again.
func Judge(cfg *config.Config, cl Claim, rec Record, r *Result, resolved bool) Judgement {
	st := (&configView{cfg}).stage(cl.Stage)
	j := Judgement{Record: rec}
	if st == nil {
		j.Stop = fmt.Sprintf("the stage %s is not in opstruss-flow.yaml any more", cl.Stage)
		return j
	}
	// A purpose names the attempt, so that each one says what it has to.
	purpose := func(what string) string { return fmt.Sprintf("%s %s %d", what, cl.Stage, cl.Attempt) }
	for i, a := range r.Actions {
		switch a.Type {
		case "comment":
			j.Posts = append(j.Posts, Note(cl.Issue, purpose(fmt.Sprint("comment ", i)), cl.Stage, a.Body))
		case "review", "reply":
			// The forge gets them.
		default:
			j.Stop = fmt.Sprintf("the stage %s asked for the action %s, which this version does not run yet", cl.Stage, a.Type)
			return j
		}
	}
	j.Type = r.Type
	j.Record.Judged = judged(cl.Stage, cl.Attempt)
	again := rec.Judged == j.Record.Judged
	if len(r.Scope) > 0 {
		j.Record.Scope = slices.Sorted(slices.Values(r.Scope))
	}
	// Each time that the issue goes back counts.
	back := func() bool {
		rounds := rec.Rounds[cl.Stage]
		if !again {
			rounds++
		}
		if rounds > cfg.Limits.ReviewRounds {
			j.Stop = fmt.Sprintf("the stage %s sent the issue back again after %d times, which is limits.review_rounds: %s",
				cl.Stage, cfg.Limits.ReviewRounds, r.Summary)
			return false
		}
		j.Record.Rounds = maps.Clone(rec.Rounds)
		if j.Record.Rounds == nil {
			j.Record.Rounds = map[string]int{}
		}
		j.Record.Rounds[cl.Stage] = rounds
		return true
	}
	switch r.Verdict {
	case Pass:
		j.To = st.Pass
		if resolved {
			if j.To = st.Conflict; !back() {
				return j
			}
		}
	case Fail:
		if st.Fail == "" {
			j.Stop = "the stage " + cl.Stage + " failed: " + r.Summary
			return j
		}
		if !back() {
			return j
		}
		j.To = st.Fail
		note := Note(cl.Issue, "", cl.Stage, r.Summary)
		note.ID = failPost(cl.Issue, cl.Stage, cl.Attempt)
		j.Posts = append(j.Posts, note)
	case Wait:
		j.Stop = "the stage " + cl.Stage + " waits for another issue, which this version does not link yet: " + r.Summary
		return j
	case NeedsInput:
		j.Stop, j.KeepWorker = "the stage "+cl.Stage+" needs an answer: "+r.Summary, true
		return j
	}
	// What answered the stop is used up.
	j.Record.Since = Record{}.Since
	return j
}

// cutText is text of at most n runes, and says where the rest is.
func cutText(text string, n int, where string) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n])) + "\n\n… the whole text is in " + where + "."
}

// docMost is the most runes of a document in a comment.
const docMost = 20_000

// SpecPost is the comment with the documents of a plan, for people to read
// and answer where they move the issue.
func SpecPost(cl Claim, docs map[string]string) Post {
	vars := map[string]string{"issue": cl.Issue}
	for _, name := range config.Documents {
		vars[name] = cutText(docs[name], docMost, "specs/"+cl.Issue+"/"+name+".md")
	}
	return Post{ID: specPost(cl.Issue, cl.Stage, cl.Attempt), Message: "spec", Vars: vars}
}
