// Package forge is the contract of a forge: where the branches of issues
// are reviewed, checked, and merged.
package forge

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Forge reads and writes the pull requests of repositories, as one identity.
type Forge interface {
	// Viewer is the account of the identity.
	Viewer(ctx context.Context) (Account, error)
	// Repository reads a repository, and whether it has a branch.
	Repository(ctx context.Context, repo Repo, branch string) (*Repository, error)
	// PullTemplate is the template of pull requests that an owner gives their
	// repositories that have none, or "".
	PullTemplate(ctx context.Context, owner string) (string, error)
	// Find gives the newest pull request of a branch of the repository
	// itself, or nil when there is none.
	Find(ctx context.Context, repo Repo, branch string) (*Pull, error)
	// Pull reads a pull request, with its checks.
	Pull(ctx context.Context, repo Repo, number int) (*Pull, error)
	// Talk reads what is said on a pull request.
	Talk(ctx context.Context, repo Repo, number int) (*Talk, error)
	// Open opens a pull request.
	Open(ctx context.Context, repo Repo, in NewPull) (*Pull, error)
	// Review reviews a pull request.
	Review(ctx context.Context, p *Pull, in NewReview) error
	// Reply answers in a thread of a review, and Resolve closes one.
	Reply(ctx context.Context, thread, body string) error
	Resolve(ctx context.Context, thread string) error
	// Merge merges a pull request.
	Merge(ctx context.Context, p *Pull, in Merge) error
}

// Repo is a repository.
type Repo struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Account is an account of the forge.
type Account struct {
	Login string
	// ID is its number.
	ID int64
}

// Repository is what the forge says of a repository.
type Repository struct {
	// Default is its default branch, or "" for a repository without commits.
	Default string
	// Visibility is public, private, or internal.
	Visibility string
	// Archived is true for one that nobody writes to any more.
	Archived bool
	// Branch is true when it has the branch that was asked for.
	Branch bool
}

// IsPullTemplate reports whether a file is the template of pull requests of
// its repository, by its name.
func IsPullTemplate(name string) bool {
	base, ext, _ := strings.Cut(strings.ToLower(name), ".")
	return base == "pull_request_template" && (ext == "md" || ext == "txt")
}

// The states of a pull request.
const (
	Open   = "open"
	Merged = "merged"
	Closed = "closed"
)

// Pull is a pull request.
type Pull struct {
	ID     string
	Number int
	URL    string
	Title  string
	Body   string
	State  string
	Draft  bool
	// Public is true for one that anyone can read.
	Public bool
	// Author is the login of who opened it.
	Author string
	// Head is its commit, and Base the branch that it goes to.
	Head string
	Base string
	// Mergeable says whether it can be merged, and Decision what its reviews
	// come to.
	Mergeable Mergeable
	Decision  Decision
	Checks    Checks
}

// Mergeable says whether a pull request can be merged.
type Mergeable string

// The values of Mergeable.
const (
	// Clean: it can.
	Clean Mergeable = "clean"
	// Unknown: the forge is looking.
	Unknown Mergeable = "unknown"
	// Behind: its branch lacks commits of its base, which a rule asks for.
	Behind Mergeable = "behind"
	// Unstable: it can, with checks that did not pass.
	Unstable Mergeable = "unstable"
	// Dirty: it conflicts with its base.
	Dirty Mergeable = "dirty"
	// Blocked: a rule of the repository holds it.
	Blocked Mergeable = "blocked"
)

// Decision is what the reviews of a pull request come to.
type Decision string

// The values of Decision. It is "" for a repository that requires none.
const (
	Approved       Decision = "approved"
	WantsChanges   Decision = "changes_requested"
	ReviewRequired Decision = "review_required"
)

// CheckState is how a check, or all checks of a commit, ended.
type CheckState string

// The states of checks.
const (
	// None: there is no check.
	None    CheckState = "none"
	Running CheckState = "running"
	Passed  CheckState = "passed"
	Failed  CheckState = "failed"
)

// Checks are the checks of a commit.
type Checks struct {
	State CheckState
	// List are those that can be read.
	List []Check
}

// Check is one check.
type Check struct {
	Name  string
	State CheckState
	// Required is true for one that a merge needs.
	Required bool
	// Says is what it says of itself.
	Says string
	URL  string
}

// Failed are the checks that did not pass.
func (c Checks) Failed() []Check {
	var failed []Check
	for _, k := range c.List {
		if k.State == Failed {
			failed = append(failed, k)
		}
	}
	return failed
}

// Talk is what is said on a pull request.
type Talk struct {
	Reviews []Review
	Threads []Thread
	// Comments are those of the conversation, the oldest first.
	Comments []Comment
}

// Comment is what someone says.
type Comment struct {
	Author string
	// Member is true for an author who belongs to the repository: its owner,
	// a member of its organization, or a collaborator.
	Member bool
	Body   string
	At     time.Time
	URL    string
}

// Review is a review of a pull request.
type Review struct {
	Comment
	// Verdict is approved, changes_requested, commented, or dismissed.
	Verdict string
	// Commit is the commit that was reviewed.
	Commit string
}

// Thread is a thread on a line of the change.
type Thread struct {
	ID       string
	Path     string
	Line     int
	Resolved bool
	// Outdated is true when the line is not in the change any more.
	Outdated bool
	Comments []Comment
}

// By is who began the thread.
func (t Thread) By() Comment {
	if len(t.Comments) == 0 {
		return Comment{}
	}
	return t.Comments[0]
}

// NewPull is a pull request to open.
type NewPull struct {
	Head, Base, Title, Body string
}

// NewReview is a review to make, of the commit.
type NewReview struct {
	Commit string
	// Approve approves it, and otherwise the review asks for changes.
	Approve  bool
	Body     string
	Comments []LineComment
}

// LineComment is a comment of a review on a line of the change.
type LineComment struct {
	Path string
	Line int
	// Left is true for a line that the change removes.
	Left bool
	Body string
}

// Merge is how a pull request is merged.
type Merge struct {
	// Method is squash, merge, or rebase.
	Method string
	// Head is the commit that it must be at.
	Head string
	// Title and Body are those of the commit, which a rebase has none of.
	Title, Body string
}

// SameLogin reports whether two logins are of one account.
func SameLogin(a, b string) bool { return a != "" && strings.EqualFold(a, b) }

// ErrRefused is an answer that comes again for the same call: what it asks
// for is not allowed, or is not there.
var ErrRefused = errors.New("the forge refused")
