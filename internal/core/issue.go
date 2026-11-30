package core

import (
	"fmt"
	"time"

	"github.com/opstruss/flow/internal/config"
)

// Full is an issue whole, as its agents get it. What people wrote in it is
// not to be trusted.
type Full struct {
	Issue
	Title string
	Body  string
	URL   string
	// Comments are the comments of the issue, the oldest first.
	Comments []Comment
}

// Comment is a comment on an issue.
type Comment struct {
	ID     string
	Author string
	Body   string
	At     time.Time
	// Reply is the id of the comment that it answers, or "".
	Reply string
}

// BoardIssue is another issue of the workspace that is open, as an agent
// gets it to see what goes on next to its own.
type BoardIssue struct {
	Key       string
	Title     string
	State     string
	Flow      string
	BlockedBy []string
}

// Told is a comment of the flow that a planner needs: one that tells a plan,
// or why a stage rejected it.
type Told struct {
	Stage   string
	Attempt int
	Rejects bool
}

// ToldOf are the comments of the flow on an issue that a planner needs, by
// their ids, from the attempts that its record counts.
func ToldOf(cfg *config.Config, issue string, rec Record) map[string]Told {
	told := map[string]Told{}
	for _, st := range cfg.Stages {
		for n := 1; n <= rec.Attempts[st.Name]; n++ {
			if st.SettingsName() == "plan" {
				told[specPost(issue, st.Name, n)] = Told{Stage: st.Name, Attempt: n}
			}
			if st.Fail != "" {
				told[failPost(issue, st.Name, n)] = Told{Stage: st.Name, Attempt: n, Rejects: true}
			}
		}
	}
	return told
}

// specPost is the id of the comment that tells the plan of an attempt, and
// failPost of the one that says why an attempt rejected its issue.
func specPost(issue, stage string, attempt int) string {
	return CommentID(issue, fmt.Sprintf("spec %s %d", stage, attempt))
}

func failPost(issue, stage string, attempt int) string {
	return CommentID(issue, fmt.Sprintf("fail %s %d", stage, attempt))
}
