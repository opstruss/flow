// Package github is the forge GitHub, through its GraphQL API.
package github

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/forge"
)

// API is the address of the API of GitHub.
const API = "https://api.github.com"

// Client calls the API with the token of one identity.
type Client struct {
	// URL is API, or a fake of it in tests.
	URL   string
	Token string
	HTTP  *http.Client
	// sleep waits between two tries, and now is the clock, for tests.
	sleep func(ctx context.Context, d time.Duration) error
	now   func() time.Time
}

var _ forge.Forge = (*Client)(nil)

// Error is an answer of the API with errors.
type Error struct {
	Status int
	// Type is the type of the first error, as NOT_FOUND.
	Type     string
	Messages []string
	// wait is how long to wait before the next call, for one that a limit of
	// the API refused.
	wait    time.Duration
	limited bool
}

func (e *Error) Error() string {
	msg := strings.Join(e.Messages, "; ")
	if e.Type != "" {
		return fmt.Sprintf("github: %s: %s", e.Type, msg)
	}
	return "github: " + msg
}

// Is makes errors.Is(err, forge.ErrRefused) true for an answer that comes
// again for the same call.
func (e *Error) Is(target error) bool {
	if target != forge.ErrRefused || e.limited {
		return false
	}
	return slices.Contains([]string{"NOT_FOUND", "FORBIDDEN", "UNPROCESSABLE", "INSUFFICIENT_SCOPES", "STALE_DATA"}, e.Type) ||
		slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity}, e.Status)
}

// tries is how often a call is made that may be made again, and waitMost
// the longest wait between two.
const (
	tries    = 4
	waitMost = 2 * time.Minute
)

// call makes a call of the API, and decodes its answer into out. again is
// true for one that can be made again whatever became of it; another one is
// made again only when a limit of the API refused it.
func (c *Client) call(ctx context.Context, method, path string, in any, again bool, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	wait := time.Second
	for try := 1; ; try++ {
		err := c.once(ctx, method, path, body, out)
		var e *Error
		api := errors.As(err, &e)
		switch {
		case err == nil || ctx.Err() != nil || try == tries:
			return err
		case api && e.limited:
			if e.wait > waitMost {
				return err
			}
			wait = max(wait, e.wait)
		case api && e.Status < http.StatusInternalServerError, !again:
			return err
		}
		if err := c.pause(ctx, wait); err != nil {
			return err
		}
		wait *= 2
	}
}

func (c *Client) pause(ctx context.Context, d time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, out any) error {
	url := c.URL
	if url == "" {
		url = API
	}
	req, err := http.NewRequestWithContext(ctx, method, url+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "opstruss-flow")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &Error{Status: resp.StatusCode}
		var answer struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &answer)
		if answer.Message == "" {
			answer.Message = fmt.Sprintf("%.200s", raw)
		}
		e.Messages = []string{fmt.Sprintf("HTTP %d: %s", resp.StatusCode, answer.Message)}
		c.limit(e, resp.Header, answer.Message)
		return e
	}
	if out == nil {
		return nil
	}
	if o, ok := out.(*graphAnswer); ok {
		o.header = resp.Header
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("github: an answer that this version does not read: %w", err)
	}
	return nil
}

// limit finds out whether a limit of the API refused a call, and how long
// to wait then.
func (c *Client) limit(e *Error, h http.Header, message string) {
	switch {
	case e.Type == "RATE_LIMITED":
	case e.Status != http.StatusForbidden && e.Status != http.StatusTooManyRequests:
		return
	case h.Get("Retry-After") == "" && h.Get("X-RateLimit-Remaining") != "0" && !strings.Contains(strings.ToLower(message), "rate limit"):
		return
	}
	e.limited, e.wait = true, time.Minute
	if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil {
		e.wait = time.Duration(s) * time.Second
	} else if at, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
		now := time.Now
		if c.now != nil {
			now = c.now
		}
		e.wait = max(time.Unix(at, 0).Sub(now()), 0)
	}
}

// graphAnswer is an answer of the GraphQL API.
type graphAnswer struct {
	Data   jsontext.Value `json:"data"`
	Errors []graphError   `json:"errors"`
	header http.Header
}

type graphError struct {
	Type    string `json:"type"`
	Path    []any  `json:"path"`
	Message string `json:"message"`
}

// in reports whether the error is in a field.
func (e graphError) in(field string) bool { return field != "" && slices.Contains(e.Path, any(field)) }

// query runs a query of the GraphQL API. Errors in the field partial leave
// the rest of the answer, and are given back.
func (c *Client) query(ctx context.Context, query string, vars map[string]any, partial string, out any) ([]graphError, error) {
	return c.graph(ctx, query, vars, true, partial, out)
}

// mutate runs a mutation.
func (c *Client) mutate(ctx context.Context, query string, input map[string]any, out any) error {
	_, err := c.graph(ctx, query, map[string]any{"input": input}, false, "", out)
	return err
}

func (c *Client) graph(ctx context.Context, query string, vars map[string]any, again bool, partial string, out any) ([]graphError, error) {
	wait := time.Second
	for try := 1; ; try++ {
		var a graphAnswer
		if err := c.call(ctx, http.MethodPost, "/graphql", map[string]any{"query": query, "variables": vars}, again, &a); err != nil {
			return nil, err
		}
		var bad, left []graphError
		for _, e := range a.Errors {
			if e.in(partial) {
				left = append(left, e)
			} else {
				bad = append(bad, e)
			}
		}
		if len(bad) == 0 {
			if out == nil {
				return left, nil
			}
			if err := json.Unmarshal(a.Data, out); err != nil {
				return left, fmt.Errorf("github: an answer that this version does not read: %w", err)
			}
			return left, nil
		}
		e := &Error{Status: http.StatusOK, Type: bad[0].Type}
		for _, b := range bad {
			e.Messages = append(e.Messages, b.Message)
		}
		c.limit(e, a.header, "")
		if !e.limited || try == tries || e.wait > waitMost {
			return nil, e
		}
		if err := c.pause(ctx, max(wait, e.wait)); err != nil {
			return nil, err
		}
		wait *= 2
	}
}

// actor is who did something, or null for an account that is gone.
type actor struct {
	Type  string `json:"__typename"`
	Login string `json:"login"`
}

// name is the login of an actor, as the API gives it for the account of its
// token: that of an app ends in [bot].
func (a *actor) name() string {
	switch {
	case a == nil:
		return ""
	case a.Type == "Bot" && !strings.HasSuffix(a.Login, "[bot]"):
		return a.Login + "[bot]"
	}
	return a.Login
}

// Viewer is the account of the identity.
func (c *Client) Viewer(ctx context.Context) (forge.Account, error) {
	var out struct {
		Viewer struct {
			Login string `json:"login"`
			ID    int64  `json:"databaseId"`
		} `json:"viewer"`
	}
	_, err := c.query(ctx, `query Viewer { viewer { login databaseId } }`, nil, "", &out)
	return forge.Account{Login: out.Viewer.Login, ID: out.Viewer.ID}, err
}

// Email is the address that GitHub knows the commits of an account by, and
// that reaches nobody.
func Email(a forge.Account) string {
	return fmt.Sprintf("%d+%s@users.noreply.github.com", a.ID, a.Login)
}

// Repository reads a repository, and whether it has a branch.
func (c *Client) Repository(ctx context.Context, repo forge.Repo, branch string) (*forge.Repository, error) {
	type ref struct {
		Name string `json:"name"`
	}
	var out struct {
		Repository struct {
			Archived   bool   `json:"isArchived"`
			Visibility string `json:"visibility"`
			Default    *ref   `json:"defaultBranchRef"`
			Branch     *ref   `json:"ref"`
		} `json:"repository"`
	}
	if _, err := c.query(ctx, `query About($owner: String!, $name: String!, $branch: String!) {
  repository(owner: $owner, name: $name) { isArchived visibility defaultBranchRef { name } ref(qualifiedName: $branch) { name } }
}`, map[string]any{"owner": repo.Owner, "name": repo.Name, "branch": "refs/heads/" + branch}, "", &out); err != nil {
		return nil, err
	}
	r := &forge.Repository{Visibility: strings.ToLower(out.Repository.Visibility), Archived: out.Repository.Archived, Branch: out.Repository.Branch != nil}
	if out.Repository.Default != nil {
		r.Default = out.Repository.Default.Name
	}
	return r, nil
}

// templateMost bounds a template, as GitHub bounds a pull request, in bytes.
const templateMost = 65_536

// PullTemplate is the template that an owner gives their repositories that
// have none: that of their public repository .github, or "".
func (c *Client) PullTemplate(ctx context.Context, owner string) (string, error) {
	vars := map[string]any{"owner": owner, "name": ".github"}
	for _, dir := range []string{".github", "", "docs"} {
		var out struct {
			Repository struct {
				Visibility string `json:"visibility"`
				Object     *struct {
					Entries []struct {
						Name string `json:"name"`
						Type string `json:"type"`
					} `json:"entries"`
				} `json:"object"`
			} `json:"repository"`
		}
		vars["at"] = "HEAD:" + dir
		_, err := c.query(ctx, `query Folder($owner: String!, $name: String!, $at: String!) {
  repository(owner: $owner, name: $name) { visibility object(expression: $at) { ... on Tree { entries { name type } } } }
}`, vars, "", &out)
		switch {
		case errors.Is(err, forge.ErrRefused):
			// There is none, or none to see.
			return "", nil
		case err != nil:
			return "", err
		case out.Repository.Visibility != "PUBLIC":
			return "", nil
		case out.Repository.Object == nil:
			continue
		}
		for _, e := range out.Repository.Object.Entries {
			if e.Type != "blob" || !forge.IsPullTemplate(e.Name) {
				continue
			}
			var file struct {
				Repository struct {
					Object *struct {
						Text      string `json:"text"`
						Truncated bool   `json:"isTruncated"`
					} `json:"object"`
				} `json:"repository"`
			}
			vars["at"] = "HEAD:" + path.Join(dir, e.Name)
			if _, err := c.query(ctx, `query File($owner: String!, $name: String!, $at: String!) {
  repository(owner: $owner, name: $name) { object(expression: $at) { ... on Blob { text isTruncated } } }
}`, vars, "", &file); err != nil {
				return "", err
			}
			if o := file.Repository.Object; o != nil && !o.Truncated && len(o.Text) <= templateMost {
				return o.Text, nil
			}
			return "", nil
		}
	}
	return "", nil
}

// pullFields are the fields of a pull request, without its checks.
const pullFields = `id number url title body state isDraft author { __typename login } headRefOid baseRefName mergeStateStatus reviewDecision repository { visibility }`

type pullNode struct {
	ID       string `json:"id"`
	Number   int    `json:"number"`
	URL      string `json:"url"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	State    string `json:"state"`
	Draft    bool   `json:"isDraft"`
	Author   *actor `json:"author"`
	Head     string `json:"headRefOid"`
	Base     string `json:"baseRefName"`
	Merge    string `json:"mergeStateStatus"`
	Decision string `json:"reviewDecision"`
	Cross    bool   `json:"isCrossRepository"`
	Repo     struct {
		Visibility string `json:"visibility"`
	} `json:"repository"`
}

func (n pullNode) pull() *forge.Pull {
	p := &forge.Pull{ID: n.ID, Number: n.Number, URL: n.URL, Title: n.Title, Body: n.Body, State: strings.ToLower(n.State), Draft: n.Draft,
		Public: n.Repo.Visibility == "PUBLIC", Author: n.Author.name(), Head: n.Head, Base: n.Base,
		Decision: forge.Decision(strings.ToLower(n.Decision))}
	switch m := strings.ToLower(n.Merge); m {
	case "clean", "has_hooks":
		p.Mergeable = forge.Clean
	case "draft":
		p.Mergeable = forge.Blocked
	default:
		p.Mergeable = forge.Mergeable(m)
	}
	return p
}

// Find gives the newest pull request of a branch of the repository itself,
// or nil when there is none. A fork may have a branch of the same name.
func (c *Client) Find(ctx context.Context, repo forge.Repo, branch string) (*forge.Pull, error) {
	var out struct {
		Repository struct {
			Pulls struct {
				Nodes []pullNode `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	}
	_, err := c.query(ctx, `query Find($owner: String!, $name: String!, $branch: String!) {
  repository(owner: $owner, name: $name) {
    pullRequests(headRefName: $branch, first: 20, orderBy: {field: CREATED_AT, direction: DESC}) {
      nodes { `+pullFields+` isCrossRepository }
    }
  }
}`, map[string]any{"owner": repo.Owner, "name": repo.Name, "branch": branch}, "", &out)
	if err != nil {
		return nil, err
	}
	for _, n := range out.Repository.Pulls.Nodes {
		if !n.Cross {
			return n.pull(), nil
		}
	}
	return nil, nil
}

// rollup is the field of the checks of a commit, which some tokens cannot
// read whole.
const rollup = "statusCheckRollup"

type contextNode struct {
	Type string `json:"__typename"`
	// Of a run of a check.
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Title      string `json:"title"`
	Summary    string `json:"summary"`
	DetailsURL string `json:"detailsUrl"`
	// Of a status of a commit.
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description"`
	TargetURL   string `json:"targetUrl"`
	Required    bool   `json:"isRequired"`
}

func (n contextNode) check() forge.Check {
	k := forge.Check{Name: n.Name, Required: n.Required, URL: n.DetailsURL}
	if n.Type == "StatusContext" {
		k.Name, k.URL, k.Says, k.State = n.Context, n.TargetURL, n.Description, stateOf(n.State)
		return k
	}
	var says []string
	for _, s := range []string{n.Title, n.Summary} {
		if s = strings.TrimSpace(s); s != "" {
			says = append(says, s)
		}
	}
	k.Says = strings.Join(says, "\n\n")
	switch {
	case n.Status != "COMPLETED":
		k.State = forge.Running
	case slices.Contains([]string{"SUCCESS", "NEUTRAL", "SKIPPED"}, n.Conclusion):
		k.State = forge.Passed
	default:
		k.State = forge.Failed
		if k.Says == "" {
			k.Says = strings.ToLower(strings.ReplaceAll(n.Conclusion, "_", " "))
		}
	}
	return k
}

// stateOf is the state of a status of a commit, or of all its checks.
func stateOf(s string) forge.CheckState {
	switch s {
	case "SUCCESS":
		return forge.Passed
	case "PENDING", "EXPECTED":
		return forge.Running
	case "":
		return forge.None
	}
	return forge.Failed
}

// pagesMost bounds how many pages of one answer are read.
const pagesMost = 10

// Pull reads a pull request, with its checks.
func (c *Client) Pull(ctx context.Context, repo forge.Repo, number int) (*forge.Pull, error) {
	var p *forge.Pull
	var after any
	for range pagesMost {
		var out struct {
			Repository struct {
				Pull *struct {
					pullNode
					Commits struct {
						Nodes []struct {
							Commit struct {
								OID    string `json:"oid"`
								Rollup *struct {
									State    string `json:"state"`
									Contexts struct {
										Page  page           `json:"pageInfo"`
										Nodes []*contextNode `json:"nodes"`
									} `json:"contexts"`
								} `json:"statusCheckRollup"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"commits"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		left, err := c.query(ctx, `query Pull($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      `+pullFields+`
      commits(last: 1) { nodes { commit { oid statusCheckRollup { state contexts(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          __typename
          ... on CheckRun { name status conclusion title summary detailsUrl isRequired(pullRequestNumber: $number) }
          ... on StatusContext { context state description targetUrl isRequired(pullRequestNumber: $number) }
        }
      } } } } }
    }
  }
}`, map[string]any{"owner": repo.Owner, "name": repo.Name, "number": number, "after": after}, rollup, &out)
		if err != nil {
			return nil, err
		}
		n := out.Repository.Pull
		if n == nil {
			return nil, &Error{Status: http.StatusNotFound, Type: "NOT_FOUND", Messages: []string{fmt.Sprintf("%s has no pull request %d", repo, number)}}
		}
		if p == nil {
			p = n.pull()
			p.Checks.State = forge.None
		}
		if len(n.Commits.Nodes) == 0 {
			return p, nil
		}
		commit := n.Commits.Nodes[0].Commit
		// The head may move between two answers.
		p.Head = commit.OID
		r := commit.Rollup
		if r == nil {
			if len(left) > 0 {
				return nil, &Error{Status: http.StatusForbidden, Type: left[0].Type,
					Messages: []string{"the token cannot read the checks of " + repo.String() + ": " + left[0].Message}}
			}
			return p, nil
		}
		for _, k := range r.Contexts.Nodes {
			if k != nil {
				p.Checks.List = append(p.Checks.List, k.check())
			}
		}
		if r.Contexts.Page.Next {
			after = r.Contexts.Page.End
			continue
		}
		p.Checks.State = stateOf(r.State)
		if len(left) == 0 {
			p.Checks.State = together(p.Checks.List)
		}
		return p, nil
	}
	p.Checks.State = together(p.Checks.List)
	return p, nil
}

// together is the state of checks: what fails is told once all of them
// ended.
func together(list []forge.Check) forge.CheckState {
	state := forge.None
	for _, k := range list {
		switch {
		case k.State == forge.Running:
			return forge.Running
		case k.State == forge.Failed || state == forge.None:
			state = k.State
		}
	}
	return state
}

type page struct {
	Next bool   `json:"hasNextPage"`
	End  string `json:"endCursor"`
}

type commentNode struct {
	Author      *actor    `json:"author"`
	Association string    `json:"authorAssociation"`
	Body        string    `json:"body"`
	At          time.Time `json:"createdAt"`
	URL         string    `json:"url"`
}

func (n commentNode) comment() forge.Comment {
	return forge.Comment{Author: n.Author.name(), Member: slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, n.Association),
		Body: n.Body, At: n.At, URL: n.URL}
}

// Talk reads what is said on a pull request.
func (c *Client) Talk(ctx context.Context, repo forge.Repo, number int) (*forge.Talk, error) {
	const comment = `author { __typename login } authorAssociation body createdAt url`
	talk := &forge.Talk{}
	var after any
	for i := range pagesMost {
		var out struct {
			Repository struct {
				Pull *struct {
					Reviews struct {
						Nodes []struct {
							commentNode
							State  string `json:"state"`
							Commit *struct {
								OID string `json:"oid"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"reviews"`
					Comments struct {
						Nodes []commentNode `json:"nodes"`
					} `json:"comments"`
					Threads struct {
						Page  page `json:"pageInfo"`
						Nodes []struct {
							ID           string `json:"id"`
							Path         string `json:"path"`
							Line         int    `json:"line"`
							OriginalLine int    `json:"originalLine"`
							Resolved     bool   `json:"isResolved"`
							Outdated     bool   `json:"isOutdated"`
							Comments     struct {
								Nodes []commentNode `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		_, err := c.query(ctx, `query Talk($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(last: 100) { nodes { `+comment+` state commit { oid } } }
      comments(last: 100) { nodes { `+comment+` } }
      reviewThreads(first: 50, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes { id path line originalLine isResolved isOutdated comments(first: 50) { nodes { `+comment+` } } }
      }
    }
  }
}`, map[string]any{"owner": repo.Owner, "name": repo.Name, "number": number, "after": after}, "", &out)
		if err != nil {
			return nil, err
		}
		n := out.Repository.Pull
		if n == nil {
			return nil, &Error{Status: http.StatusNotFound, Type: "NOT_FOUND", Messages: []string{fmt.Sprintf("%s has no pull request %d", repo, number)}}
		}
		if i == 0 {
			for _, r := range n.Reviews.Nodes {
				// A review that is not sent yet is of its author alone.
				if r.State == "PENDING" {
					continue
				}
				review := forge.Review{Comment: r.comment(), Verdict: strings.ToLower(r.State)}
				if r.Commit != nil {
					review.Commit = r.Commit.OID
				}
				talk.Reviews = append(talk.Reviews, review)
			}
			for _, cn := range n.Comments.Nodes {
				talk.Comments = append(talk.Comments, cn.comment())
			}
		}
		for _, t := range n.Threads.Nodes {
			thread := forge.Thread{ID: t.ID, Path: t.Path, Line: t.Line, Resolved: t.Resolved, Outdated: t.Outdated}
			if thread.Line == 0 {
				thread.Line = t.OriginalLine
			}
			for _, cn := range t.Comments.Nodes {
				thread.Comments = append(thread.Comments, cn.comment())
			}
			talk.Threads = append(talk.Threads, thread)
		}
		if !n.Threads.Page.Next {
			break
		}
		after = n.Threads.Page.End
	}
	return talk, nil
}

// Open opens a pull request.
func (c *Client) Open(ctx context.Context, repo forge.Repo, in forge.NewPull) (*forge.Pull, error) {
	var id struct {
		Repository struct {
			ID string `json:"id"`
		} `json:"repository"`
	}
	if _, err := c.query(ctx, `query Repository($owner: String!, $name: String!) { repository(owner: $owner, name: $name) { id } }`,
		map[string]any{"owner": repo.Owner, "name": repo.Name}, "", &id); err != nil {
		return nil, err
	}
	var out struct {
		Create struct {
			Pull pullNode `json:"pullRequest"`
		} `json:"createPullRequest"`
	}
	err := c.mutate(ctx, `mutation Open($input: CreatePullRequestInput!) { createPullRequest(input: $input) { pullRequest { `+pullFields+` } } }`,
		map[string]any{"repositoryId": id.Repository.ID, "headRefName": in.Head, "baseRefName": in.Base, "title": in.Title, "body": in.Body}, &out)
	if err != nil {
		return nil, err
	}
	return out.Create.Pull.pull(), nil
}

// Review reviews a pull request.
func (c *Client) Review(ctx context.Context, p *forge.Pull, in forge.NewReview) error {
	event := "REQUEST_CHANGES"
	if in.Approve {
		event = "APPROVE"
	}
	threads := []map[string]any{}
	for _, l := range in.Comments {
		side := "RIGHT"
		if l.Left {
			side = "LEFT"
		}
		threads = append(threads, map[string]any{"path": l.Path, "line": l.Line, "side": side, "body": l.Body})
	}
	return c.mutate(ctx, `mutation Review($input: AddPullRequestReviewInput!) { addPullRequestReview(input: $input) { pullRequestReview { id } } }`,
		map[string]any{"pullRequestId": p.ID, "commitOID": in.Commit, "event": event, "body": in.Body, "threads": threads}, nil)
}

// Reply answers in a thread of a review.
func (c *Client) Reply(ctx context.Context, thread, body string) error {
	return c.mutate(ctx, `mutation Reply($input: AddPullRequestReviewThreadReplyInput!) { addPullRequestReviewThreadReply(input: $input) { comment { id } } }`,
		map[string]any{"pullRequestReviewThreadId": thread, "body": body}, nil)
}

// Resolve closes a thread of a review.
func (c *Client) Resolve(ctx context.Context, thread string) error {
	return c.mutate(ctx, `mutation Resolve($input: ResolveReviewThreadInput!) { resolveReviewThread(input: $input) { thread { id } } }`,
		map[string]any{"threadId": thread}, nil)
}

// Merge merges a pull request.
func (c *Client) Merge(ctx context.Context, p *forge.Pull, in forge.Merge) error {
	input := map[string]any{"pullRequestId": p.ID, "expectedHeadOid": in.Head, "mergeMethod": strings.ToUpper(in.Method)}
	if in.Method != "rebase" {
		input["commitHeadline"], input["commitBody"] = in.Title, in.Body
	}
	return c.mutate(ctx, `mutation Merge($input: MergePullRequestInput!) { mergePullRequest(input: $input) { pullRequest { id } } }`, input, nil)
}
