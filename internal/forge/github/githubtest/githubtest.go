// Package githubtest is a fake of GitHub for tests: repositories, whose
// commits are in bare repositories of git, with their pull requests,
// reviews, and checks. It answers the queries of package github by their
// names, with what they select and no more.
package githubtest

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/opstruss/flow/internal/git"
)

// Data is what the fake holds.
type Data struct {
	// Logins are the accounts of the tokens that the fake takes.
	Logins map[string]string `json:"logins"`
	// Apps are the installations of apps, by their numbers.
	Apps  map[string]Installation `json:"apps,omitempty"`
	Repos []*Repo                 `json:"repos"`
	// Failures are the answers in place of the next ones, one each.
	Failures []Failure `json:"failures,omitempty"`
	// Last numbers what is made.
	Last int `json:"last"`
	// Calls are the names of the operations that came.
	Calls []string `json:"calls"`
}

// Installation is an installation of an app: a token, and what it may do.
type Installation struct {
	Token       string            `json:"token"`
	Permissions map[string]string `json:"permissions"`
}

// Repo is a repository. One that is private is there for its members alone.
type Repo struct {
	Owner    string `json:"owner"`
	Name     string `json:"name"`
	Public   bool   `json:"public"`
	Archived bool   `json:"archived"`
	// Members are the accounts that belong to it.
	Members []string `json:"members"`
	// Strict asks for branches that hold all of their base, Approvals for as
	// many reviews, and Required for checks with the names. Dismiss takes an
	// approval back when a commit comes after it.
	Strict    bool     `json:"strict"`
	Approvals int      `json:"approvals"`
	Required  []string `json:"required"`
	Dismiss   bool     `json:"dismiss"`
	// Checks are the checks of each commit, and those with "*" of every one
	// without its own.
	Checks map[string][]Check `json:"checks"`
	Pulls  []*Pull            `json:"pulls"`
}

// Check is a check of a commit: one that Status makes a status.
type Check struct {
	Name string `json:"name"`
	// State is success, failure, or pending.
	State  string `json:"state"`
	Says   string `json:"says"`
	Status bool   `json:"status"`
}

// Pull is a pull request.
type Pull struct {
	Number int    `json:"number"`
	Author string `json:"author"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Head   string `json:"head"`
	Base   string `json:"base"`
	// State is OPEN, MERGED, or CLOSED.
	State string `json:"state"`
	Draft bool   `json:"draft"`
	// Cross is true for one from a fork.
	Cross bool `json:"cross"`
	// Commit is its last commit once it is not open.
	Commit   string     `json:"commit"`
	Reviews  []*Review  `json:"reviews"`
	Threads  []*Thread  `json:"threads"`
	Comments []*Comment `json:"comments"`
	// Unknown is how often it does not know yet whether it can be merged.
	Unknown int `json:"unknown"`
}

// Review is a review of a pull request.
type Review struct {
	Comment
	// State is APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, or PENDING.
	State  string `json:"state"`
	Commit string `json:"commit"`
}

// Thread is a thread on a line.
type Thread struct {
	ID       string     `json:"id"`
	Path     string     `json:"path"`
	Line     int        `json:"line"`
	Left     bool       `json:"left"`
	Resolved bool       `json:"resolved"`
	Comments []*Comment `json:"comments"`
}

// Comment is what someone says.
type Comment struct {
	Author string    `json:"author"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

// Failure is an answer of the API that is none, to the next call, or to the
// next one of an operation.
type Failure struct {
	On     string            `json:"on"`
	Status int               `json:"status"`
	Header map[string]string `json:"header"`
	Body   string            `json:"body"`
}

// Server is the fake. Dir holds its repositories, as
// git/<owner>/<name>.git.
type Server struct {
	Dir  string
	mu   sync.Mutex
	data Data
}

// New makes a fake that holds data.
func New(dir string, data Data) *Server { return &Server{Dir: dir, data: data} }

// Data is what the fake holds now.
func (s *Server) Data() Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data
}

// Edit changes what the fake holds.
func (s *Server) Edit(fn func(d *Data)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.data)
}

// Repo finds a repository, or nil.
func (d *Data) Repo(owner, name string) *Repo {
	for _, r := range d.Repos {
		if strings.EqualFold(r.Owner, owner) && strings.EqualFold(r.Name, name) {
			return r
		}
	}
	return nil
}

// Pull finds a pull request of a repository, or nil.
func (r *Repo) Pull(number int) *Pull {
	for _, p := range r.Pulls {
		if p.Number == number {
			return p
		}
	}
	return nil
}

// ID makes an id.
func (d *Data) ID(prefix string) string {
	d.Last++
	return fmt.Sprintf("%s_%d", prefix, d.Last)
}

// object is an object of the API, with the fields that it has.
type object map[string]any

// apiError is an error of the GraphQL API.
type apiError struct{ typ, message string }

func (e *apiError) Error() string { return e.message }

func unprocessable(format string, args ...any) error {
	return &apiError{"UNPROCESSABLE", fmt.Sprintf(format, args...)}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail(w, "") {
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/app/installations/"); ok {
		app, ok := s.data.Apps[strings.TrimSuffix(id, "/access_tokens")]
		if !ok {
			http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.MarshalWrite(w, app)
		return
	}
	login := s.data.Logins[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if login == "" {
		http.Error(w, `{"message": "Bad credentials"}`, http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/graphql" || r.Method != http.MethodPost {
		http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
		return
	}
	var in struct {
		Query     string         `json:"query"`
		Variables jsontext.Value `json:"variables"`
	}
	if err := json.UnmarshalRead(r.Body, &in); err != nil {
		http.Error(w, `{"message": "Problems parsing JSON"}`, http.StatusBadRequest)
		return
	}
	name, sub, err := operation(in.Query)
	var data any
	if err == nil {
		s.data.Calls = append(s.data.Calls, name)
		if s.fail(w, name) {
			return
		}
		data, err = s.answer(r.Context(), login, name, in.Variables)
	}
	if err == nil {
		data, err = prune(data, sub)
	}
	answer := map[string]any{"data": data}
	if err != nil {
		e := map[string]any{"message": err.Error()}
		var ae *apiError
		if errors.As(err, &ae) {
			e["type"] = ae.typ
		}
		answer = map[string]any{"data": nil, "errors": []any{e}}
	}
	_ = json.MarshalWrite(w, answer, json.Deterministic(true))
}

// fail answers with the next failure, when it is on the operation.
func (s *Server) fail(w http.ResponseWriter, on string) bool {
	if len(s.data.Failures) == 0 || s.data.Failures[0].On != on {
		return false
	}
	f := s.data.Failures[0]
	s.data.Failures = s.data.Failures[1:]
	for k, v := range f.Header {
		w.Header().Set(k, v)
	}
	w.WriteHeader(f.Status)
	_, _ = w.Write([]byte(f.Body))
	return true
}

// vars are the variables of the operations.
type vars struct {
	Owner  string `json:"owner"`
	Name   string `json:"name"`
	Branch string `json:"branch"`
	At     string `json:"at"`
	Number int    `json:"number"`
	After  string `json:"after"`
	Input  struct {
		Repository string `json:"repositoryId"`
		Head       string `json:"headRefName"`
		Base       string `json:"baseRefName"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		Pull       string `json:"pullRequestId"`
		Commit     string `json:"commitOID"`
		Event      string `json:"event"`
		Threads    []struct {
			Path string `json:"path"`
			Line int    `json:"line"`
			Side string `json:"side"`
			Body string `json:"body"`
		} `json:"threads"`
		ReplyTo  string `json:"pullRequestReviewThreadId"`
		Thread   string `json:"threadId"`
		Expected string `json:"expectedHeadOid"`
		Method   string `json:"mergeMethod"`
		Headline string `json:"commitHeadline"`
		Message  string `json:"commitBody"`
	} `json:"input"`
}

func (s *Server) answer(ctx context.Context, login, name string, raw jsontext.Value) (any, error) {
	var v vars
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &v, json.RejectUnknownMembers(true)); err != nil {
			return nil, err
		}
	}
	d := &s.data
	if name == "Viewer" {
		return object{"viewer": object{"__typename": "User", "login": login, "databaseId": d.accountID(login)}}, nil
	}
	if slices.Contains([]string{"Repository", "About", "Folder", "File", "Find", "Pull", "Talk"}, name) {
		repo := d.Repo(v.Owner, v.Name)
		if repo == nil || !repo.Public && !slices.Contains(repo.Members, login) {
			return nil, &apiError{"NOT_FOUND", fmt.Sprintf("Could not resolve to a Repository with the name '%s/%s'.", v.Owner, v.Name)}
		}
		o := object{"__typename": "Repository", "id": "R_" + repo.Owner + "/" + repo.Name, "isArchived": repo.Archived, "visibility": repo.visibility()}
		switch name {
		case "About":
			o["defaultBranchRef"], o["ref"] = s.branch(ctx, repo, "main"), s.branch(ctx, repo, strings.TrimPrefix(v.Branch, "refs/heads/"))
		case "Folder", "File":
			o["object"] = s.object(ctx, repo, v.At)
		case "Find":
			var nodes []any
			for _, p := range slices.Backward(repo.Pulls) {
				if p.Head == v.Branch {
					n, err := s.pull(ctx, repo, p)
					if err != nil {
						return nil, err
					}
					nodes = append(nodes, n)
				}
			}
			o["pullRequests"] = object{"nodes": nodes}
		case "Pull", "Talk":
			p := repo.Pull(v.Number)
			if p == nil {
				return nil, &apiError{"NOT_FOUND", fmt.Sprintf("Could not resolve to a PullRequest with the number of %d.", v.Number)}
			}
			n, err := s.pull(ctx, repo, p)
			if err != nil {
				return nil, err
			}
			o["pullRequest"] = n
		}
		return object{"repository": o}, nil
	}
	if name == "Open" {
		return s.open(ctx, login, v)
	}
	repo, p, thread := d.find(v.Input.Pull, v.Input.ReplyTo+v.Input.Thread)
	if p == nil {
		return nil, &apiError{"NOT_FOUND", "Could not resolve to a node with the global id"}
	}
	now := time.Now().UTC()
	switch name {
	case "Review":
		return s.review(ctx, login, repo, p, v, now)
	case "Reply":
		thread.Comments = append(thread.Comments, &Comment{Author: login, Body: v.Input.Body, At: now})
		return object{"addPullRequestReviewThreadReply": object{"comment": object{"id": d.ID("PRRC")}}}, nil
	case "Resolve":
		thread.Resolved = true
		return object{"resolveReviewThread": object{"thread": object{"id": thread.ID}}}, nil
	case "Merge":
		return s.merge(ctx, login, repo, p, v)
	}
	return nil, fmt.Errorf("no operation %s", name)
}

func pullID(repo *Repo, p *Pull) string {
	return fmt.Sprintf("PR_%s/%s#%d", repo.Owner, repo.Name, p.Number)
}

// find finds a pull request by its id, or by a thread of it.
func (d *Data) find(id, thread string) (*Repo, *Pull, *Thread) {
	for _, repo := range d.Repos {
		for _, p := range repo.Pulls {
			if id != "" && pullID(repo, p) == id {
				return repo, p, nil
			}
			for _, t := range p.Threads {
				if thread != "" && t.ID == thread {
					return repo, p, t
				}
			}
		}
	}
	return nil, nil, nil
}

func (s *Server) git(repo *Repo) git.Git {
	return git.Git{Dir: filepath.Join(s.Dir, "git", repo.Owner, repo.Name+".git")}
}

func (r *Repo) visibility() string {
	if r.Public {
		return "PUBLIC"
	}
	return "PRIVATE"
}

// accountID is the number of an account: its place among those that the fake
// knows.
func (d *Data) accountID(login string) int {
	return 1 + slices.Index(slices.Compact(slices.Sorted(maps.Values(d.Logins))), login)
}

// branch is a branch of a repository, or null.
func (s *Server) branch(ctx context.Context, repo *Repo, name string) any {
	if s.commit(ctx, repo, name) == "" {
		return nil
	}
	return object{"__typename": "Ref", "name": name}
}

// object is a folder or a file of a repository, by an expression as
// HEAD:docs, or null.
func (s *Server) object(ctx context.Context, repo *Repo, at string) any {
	g := s.git(repo)
	kind, err := g.Run(ctx, "cat-file", "-t", at)
	if err != nil {
		return nil
	}
	if strings.TrimSpace(kind) == "blob" {
		text, err := g.Run(ctx, "cat-file", "blob", at)
		if err != nil {
			return nil
		}
		return object{"__typename": "Blob", "text": text, "isTruncated": len(text) > 512_000}
	}
	out, err := g.Run(ctx, "ls-tree", "-z", at)
	if err != nil {
		return nil
	}
	var entries []any
	for _, l := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if what, name, ok := strings.Cut(l, "\t"); ok {
			entries = append(entries, object{"__typename": "TreeEntry", "name": name, "type": strings.Fields(what)[1]})
		}
	}
	return object{"__typename": "Tree", "entries": entries}
}

// commit is the commit of a branch, or "".
func (s *Server) commit(ctx context.Context, repo *Repo, branch string) string {
	out, err := s.git(repo).Run(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// HeadOf is the last commit of a pull request.
func (s *Server) headOf(ctx context.Context, repo *Repo, p *Pull) string {
	if p.Commit != "" {
		return p.Commit
	}
	return s.commit(ctx, repo, p.Head)
}

func actor(login string) any {
	if login == "" {
		return nil
	}
	if name, ok := strings.CutSuffix(login, "[bot]"); ok {
		return object{"__typename": "Bot", "login": name}
	}
	return object{"__typename": "User", "login": login}
}

func (r *Repo) comment(c *Comment) object {
	association := "NONE"
	switch {
	case c.Author == r.Owner:
		association = "OWNER"
	case slices.Contains(r.Members, c.Author):
		association = "COLLABORATOR"
	}
	return object{"__typename": "Comment", "author": actor(c.Author), "authorAssociation": association, "body": c.Body,
		"createdAt": c.At.Format(time.RFC3339), "url": "https://github.com/" + r.Owner + "/" + r.Name + "/comment"}
}

// checks are the checks of a commit.
func (r *Repo) checks(commit string) []Check {
	if c, ok := r.Checks[commit]; ok {
		return c
	}
	return r.Checks["*"]
}

// decision is what the reviews of a pull request come to.
func (r *Repo) decision(p *Pull) (decision any, approvals int) {
	last := map[string]string{}
	for _, rv := range p.Reviews {
		if rv.State == "APPROVED" || rv.State == "CHANGES_REQUESTED" || rv.State == "DISMISSED" {
			last[rv.Author] = rv.State
		}
	}
	wants := false
	for _, state := range last {
		switch state {
		case "APPROVED":
			approvals++
		case "CHANGES_REQUESTED":
			wants = true
		}
	}
	switch {
	case r.Approvals == 0:
		return nil, approvals
	case wants:
		return "CHANGES_REQUESTED", approvals
	case approvals >= r.Approvals:
		return "APPROVED", approvals
	}
	return "REVIEW_REQUIRED", approvals
}

// mergeable is the merge state of a pull request.
func (s *Server) mergeable(ctx context.Context, repo *Repo, p *Pull, head string) string {
	if p.State != "OPEN" || head == "" {
		return "UNKNOWN"
	}
	if p.Unknown > 0 {
		p.Unknown--
		return "UNKNOWN"
	}
	g := s.git(repo)
	base := s.commit(ctx, repo, p.Base)
	if _, err := g.Run(ctx, "merge-tree", "--write-tree", base, head); err != nil {
		return "DIRTY"
	}
	if p.Draft {
		return "DRAFT"
	}
	states := map[string]string{}
	unstable := false
	for _, c := range repo.checks(head) {
		states[c.Name] = c.State
		unstable = unstable || c.State != "success"
	}
	for _, name := range repo.Required {
		if states[name] != "success" {
			return "BLOCKED"
		}
	}
	if d, _ := repo.decision(p); d != nil && d != "APPROVED" {
		return "BLOCKED"
	}
	if _, err := g.Run(ctx, "merge-base", "--is-ancestor", base, head); err != nil && repo.Strict {
		return "BEHIND"
	}
	if unstable {
		return "UNSTABLE"
	}
	return "CLEAN"
}

func (s *Server) pull(ctx context.Context, repo *Repo, p *Pull) (object, error) {
	head := s.headOf(ctx, repo, p)
	if repo.Dismiss {
		for _, rv := range p.Reviews {
			if rv.State == "APPROVED" && rv.Commit != head {
				rv.State = "DISMISSED"
			}
		}
	}
	decision, _ := repo.decision(p)
	o := object{"__typename": "PullRequest", "id": pullID(repo, p), "number": p.Number,
		"url":   fmt.Sprintf("https://github.com/%s/%s/pull/%d", repo.Owner, repo.Name, p.Number),
		"title": p.Title, "body": p.Body, "state": p.State, "isDraft": p.Draft, "isCrossRepository": p.Cross, "author": actor(p.Author),
		"headRefOid": head, "baseRefName": p.Base, "mergeStateStatus": s.mergeable(ctx, repo, p, head), "reviewDecision": decision,
		"repository": object{"__typename": "Repository", "visibility": repo.visibility()}}
	var rollup any
	if checks := repo.checks(head); len(checks) > 0 {
		var nodes []any
		state := "SUCCESS"
		for _, c := range checks {
			switch {
			case c.State == "pending" && state == "SUCCESS":
				state = "PENDING"
			case c.State == "failure":
				state = "FAILURE"
			}
			required := slices.Contains(repo.Required, c.Name)
			url := "https://ci.example.invalid/" + c.Name
			if c.Status {
				nodes = append(nodes, object{"__typename": "StatusContext", "context": c.Name, "state": strings.ToUpper(c.State),
					"description": c.Says, "targetUrl": url, "isRequired": required})
				continue
			}
			n := object{"__typename": "CheckRun", "name": c.Name, "status": "COMPLETED", "conclusion": strings.ToUpper(c.State),
				"title": nil, "summary": c.Says, "detailsUrl": url, "isRequired": required}
			if c.State == "pending" {
				n["status"], n["conclusion"] = "IN_PROGRESS", nil
			}
			nodes = append(nodes, n)
		}
		rollup = object{"__typename": "StatusCheckRollup", "state": state, "contexts": object{"nodes": nodes,
			"pageInfo": object{"hasNextPage": false, "endCursor": nil}}}
	}
	o["commits"] = object{"nodes": []any{object{"commit": object{"oid": head, "statusCheckRollup": rollup}}}}
	var reviews, comments, threads []any
	for _, rv := range p.Reviews {
		n := repo.comment(&rv.Comment)
		n["state"], n["commit"] = rv.State, object{"oid": rv.Commit}
		reviews = append(reviews, n)
	}
	for _, c := range p.Comments {
		comments = append(comments, repo.comment(c))
	}
	for _, t := range p.Threads {
		var said []any
		for _, c := range t.Comments {
			said = append(said, repo.comment(c))
		}
		threads = append(threads, object{"__typename": "PullRequestReviewThread", "id": t.ID, "path": t.Path, "line": t.Line, "originalLine": t.Line,
			"isResolved": t.Resolved, "isOutdated": false, "comments": object{"nodes": said}})
	}
	o["reviews"], o["comments"] = object{"nodes": reviews}, object{"nodes": comments}
	o["reviewThreads"] = object{"nodes": threads, "pageInfo": object{"hasNextPage": false, "endCursor": nil}}
	return o, nil
}

func (s *Server) open(ctx context.Context, login string, v vars) (any, error) {
	in := v.Input
	owner, name, _ := strings.Cut(strings.TrimPrefix(in.Repository, "R_"), "/")
	repo := s.data.Repo(owner, name)
	if repo == nil {
		return nil, &apiError{"NOT_FOUND", "Could not resolve to a node with the global id of '" + in.Repository + "'."}
	}
	head, base := s.commit(ctx, repo, in.Head), s.commit(ctx, repo, in.Base)
	switch {
	case head == "":
		return nil, unprocessable("Head sha can't be blank, Head ref must be a branch")
	case base == "":
		return nil, unprocessable("Base sha can't be blank, Base ref must be a branch")
	}
	if n, err := s.git(repo).Run(ctx, "rev-list", "--count", base+".."+head); err != nil || strings.TrimSpace(n) == "0" {
		return nil, unprocessable("No commits between %s and %s", in.Base, in.Head)
	}
	last := 0
	for _, r := range s.data.Repos {
		for _, p := range r.Pulls {
			last = max(last, p.Number)
			if r == repo && p.State == "OPEN" && p.Head == in.Head {
				return nil, unprocessable("A pull request already exists for %s:%s.", repo.Owner, in.Head)
			}
		}
	}
	p := &Pull{Number: last + 1, Author: login, Title: in.Title, Body: in.Body, Head: in.Head, Base: in.Base, State: "OPEN"}
	repo.Pulls = append(repo.Pulls, p)
	o, err := s.pull(ctx, repo, p)
	return object{"createPullRequest": object{"pullRequest": o}}, err
}

func (s *Server) review(ctx context.Context, login string, repo *Repo, p *Pull, v vars, now time.Time) (any, error) {
	in := v.Input
	state, ok := map[string]string{"APPROVE": "APPROVED", "REQUEST_CHANGES": "CHANGES_REQUESTED"}[in.Event]
	switch {
	case !ok:
		return nil, unprocessable("no event %s", in.Event)
	case login == p.Author:
		return nil, unprocessable("Review Can not %s on your own pull request", strings.ToLower(strings.ReplaceAll(in.Event, "_", " ")))
	case in.Event == "REQUEST_CHANGES" && in.Body == "":
		return nil, unprocessable("Review Body can't be blank")
	}
	head := s.headOf(ctx, repo, p)
	if _, err := s.git(repo).Run(ctx, "merge-base", "--is-ancestor", in.Commit, head); err != nil {
		return nil, unprocessable("Commit is not part of the pull request")
	}
	base, err := s.git(repo).Run(ctx, "merge-base", p.Base, in.Commit)
	if err != nil {
		return nil, err
	}
	files, err := s.git(repo).Diff(ctx, strings.TrimSpace(base), in.Commit, 3)
	if err != nil {
		return nil, err
	}
	for _, t := range in.Threads {
		if !slices.ContainsFunc(files, func(f git.File) bool { return f.Path == t.Path && f.Shows(t.Line, t.Side == "LEFT") }) {
			return nil, unprocessable("Pull request review thread line must be part of the diff")
		}
	}
	p.Reviews = append(p.Reviews, &Review{Comment: Comment{Author: login, Body: in.Body, At: now}, State: state, Commit: in.Commit})
	for _, t := range in.Threads {
		p.Threads = append(p.Threads, &Thread{ID: s.data.ID("PRRT"), Path: t.Path, Line: t.Line, Left: t.Side == "LEFT",
			Comments: []*Comment{{Author: login, Body: t.Body, At: now}}})
	}
	return object{"addPullRequestReview": object{"pullRequestReview": object{"id": s.data.ID("PRR")}}}, nil
}

func (s *Server) merge(ctx context.Context, login string, repo *Repo, p *Pull, v vars) (any, error) {
	in, g := v.Input, s.git(repo)
	head := s.headOf(ctx, repo, p)
	switch m := s.mergeable(ctx, repo, p, head); {
	case p.State != "OPEN":
		return nil, unprocessable("Pull request is in %s status", strings.ToLower(p.State))
	case in.Expected != head:
		return nil, unprocessable("Head branch was modified. Review and try the merge again.")
	case m != "CLEAN" && m != "UNSTABLE":
		return nil, unprocessable("Pull Request is not mergeable: %s", m)
	}
	base := s.commit(ctx, repo, p.Base)
	run := func(args ...string) (string, error) {
		out, err := g.Run(ctx, append([]string{"-c", "user.name=" + login, "-c", "user.email=" + login + "@example.invalid"}, args...)...)
		return strings.TrimSpace(out), err
	}
	tree, err := run("merge-tree", "--write-tree", base, head)
	if err != nil {
		return nil, err
	}
	message := strings.TrimSpace(in.Headline + "\n\n" + in.Message)
	args := []string{"commit-tree", tree, "-p", base}
	switch in.Method {
	case "SQUASH":
	case "MERGE":
		args = append(args, "-p", head)
	case "REBASE":
		merges, err := run("rev-list", "--count", "--merges", base+".."+head)
		if err != nil || merges != "0" {
			return nil, unprocessable("This branch can't be rebased")
		}
		if message, err = run("log", "-1", "--format=%B", head); err != nil {
			return nil, err
		}
	default:
		return nil, unprocessable("no method %s", in.Method)
	}
	commit, err := run(append(args, "-m", message)...)
	if err != nil {
		return nil, err
	}
	if _, err := run("update-ref", "refs/heads/"+p.Base, commit, base); err != nil {
		return nil, err
	}
	p.State, p.Commit = "MERGED", head
	return object{"mergePullRequest": object{"pullRequest": object{"id": pullID(repo, p)}}}, nil
}
