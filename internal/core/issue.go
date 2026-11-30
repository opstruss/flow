package core

import "time"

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
