package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/forge"
	"github.com/opstruss/flow/internal/forge/github/githubtest"
	"github.com/opstruss/flow/internal/git"
)

var app = forge.Repo{Owner: "acme", Name: "app"}

// site is a fake of GitHub with one repository, which has the branch fix/x
// besides main.
type site struct {
	*githubtest.Server
	t      *testing.T
	url    string
	person git.Git
	slept  []time.Duration
}

func newSite(t *testing.T) *site {
	t.Helper()
	dir := t.TempDir()
	bare := filepath.Join(dir, "git", "acme", "app.git")
	s := &site{t: t, person: git.Git{Dir: filepath.Join(dir, "person")}}
	if err := os.MkdirAll(s.person.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s.git("init", "--quiet", "--bare", "--initial-branch=main", bare)
	s.git("init", "--quiet", "--initial-branch=main")
	s.git("remote", "add", "origin", bare)
	s.commit("a.txt", strings.Repeat("line\n", 20))
	s.git("push", "--quiet", "origin", "main")
	s.git("switch", "--quiet", "-c", "fix/x")
	s.commit("a.txt", strings.Repeat("line\n", 9)+"changed\n"+strings.Repeat("line\n", 10))
	s.git("push", "--quiet", "origin", "fix/x")
	s.Server = githubtest.New(dir, githubtest.Data{
		Logins: map[string]string{"t-author": "author", "t-reviewer": "reviewer", "t-app": "flow[bot]"},
		Repos:  []*githubtest.Repo{{Owner: "acme", Name: "app", Members: []string{"author", "reviewer"}, Checks: map[string][]githubtest.Check{}}},
	})
	srv := httptest.NewServer(s.Server)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *site) git(args ...string) string {
	s.t.Helper()
	out, err := s.person.Run(context.Background(), args...)
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func (s *site) commit(file, text string) string {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.person.Dir, file), []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
	s.git("add", "-A")
	s.git("-c", "user.name=a", "-c", "user.email=a@example.invalid", "commit", "--quiet", "-m", "change "+file)
	return s.git("rev-parse", "HEAD")
}

// as is a client with the token of an account.
func (s *site) as(login string) *Client {
	return &Client{URL: s.url, Token: "t-" + login, sleep: func(_ context.Context, d time.Duration) error {
		s.slept = append(s.slept, d)
		return nil
	}}
}

func (s *site) open() *forge.Pull {
	s.t.Helper()
	p, err := s.as("author").Open(context.Background(), app, forge.NewPull{Head: "fix/x", Base: "main", Title: "fix: x", Body: "why"})
	if err != nil {
		s.t.Fatal(err)
	}
	return p
}

func TestOpenAndFind(t *testing.T) {
	s := newSite(t)
	ctx := context.Background()
	c := s.as("author")
	who, err := c.Viewer(ctx)
	if err != nil || who != (forge.Account{Login: "author", ID: 1}) || Email(who) != "1+author@users.noreply.github.com" {
		t.Errorf("viewer %v, %v", who, err)
	}
	if p, err := c.Find(ctx, app, "fix/x"); err != nil || p != nil {
		t.Errorf("found %v, %v", p, err)
	}
	p := s.open()
	want := &forge.Pull{ID: p.ID, Number: 1, URL: "https://github.com/acme/app/pull/1", Title: "fix: x", Body: "why", State: forge.Open,
		Author: "author", Head: s.git("rev-parse", "HEAD"), Base: "main", Mergeable: forge.Clean}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("opened %+v, want %+v", p, want)
	}
	if found, err := c.Find(ctx, app, "fix/x"); err != nil || !reflect.DeepEqual(found, want) {
		t.Errorf("found %+v, %v", found, err)
	}
	// A fork may have a branch of the same name.
	s.Edit(func(d *githubtest.Data) {
		d.Repos[0].Pulls = append(d.Repos[0].Pulls, &githubtest.Pull{Number: 2, Head: "fix/x", Base: "main", State: "OPEN", Cross: true})
	})
	if found, err := c.Find(ctx, app, "fix/x"); err != nil || found.Number != 1 {
		t.Errorf("found %+v, %v", found, err)
	}
	_, err = c.Open(ctx, app, forge.NewPull{Head: "fix/x", Base: "main", Title: "again"})
	if !errors.Is(err, forge.ErrRefused) || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("opened twice: %v", err)
	}
	if _, err := c.Find(ctx, forge.Repo{Owner: "acme", Name: "none"}, "x"); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("a repository that is not there: %v", err)
	}
	if _, err := c.Pull(ctx, app, 9); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("a pull request that is not there: %v", err)
	}
}

func TestRepository(t *testing.T) {
	s := newSite(t)
	ctx := context.Background()
	c := s.as("author")
	for branch, want := range map[string]forge.Repository{
		"main":  {Default: "main", Visibility: "private", Branch: true},
		"fix/x": {Default: "main", Visibility: "private", Branch: true},
		"none":  {Default: "main", Visibility: "private"},
		"":      {Default: "main", Visibility: "private"},
	} {
		if r, err := c.Repository(ctx, app, branch); err != nil || *r != want {
			t.Errorf("%q: %+v, %v", branch, r, err)
		}
	}
	s.Edit(func(d *githubtest.Data) { d.Repos[0].Public, d.Repos[0].Archived = true, true })
	if r, err := s.as("app").Repository(ctx, app, ""); err != nil || r.Visibility != "public" || !r.Archived {
		t.Errorf("%+v, %v", r, err)
	}
	s.Edit(func(d *githubtest.Data) { d.Repos[0].Public = false })
	if _, err := s.as("app").Repository(ctx, app, ""); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("one that is not there for the account: %v", err)
	}
	s.Edit(func(d *githubtest.Data) {
		s.git("init", "--quiet", "--bare", "--initial-branch=main", filepath.Join(s.Dir, "git", "acme", "empty.git"))
		d.Repos = append(d.Repos, &githubtest.Repo{Owner: "acme", Name: "empty", Public: true})
	})
	if r, err := c.Repository(ctx, forge.Repo{Owner: "acme", Name: "empty"}, ""); err != nil || r.Default != "" {
		t.Errorf("one without commits: %+v, %v", r, err)
	}
}

// The template of an owner is where GitHub looks for it, in their public
// repository .github.
func TestPullTemplate(t *testing.T) {
	s := newSite(t)
	ctx := context.Background()
	c := s.as("author")
	is := func(what, want string) {
		t.Helper()
		if got, err := c.PullTemplate(ctx, "acme"); err != nil || got != want {
			t.Errorf("%s: %q, %v", what, got, err)
		}
	}
	is("no repository .github", "")
	bare := filepath.Join(s.Dir, "git", "acme", ".github.git")
	s.git("init", "--quiet", "--bare", "--initial-branch=main", bare)
	s.Edit(func(d *githubtest.Data) {
		d.Repos = append(d.Repos, &githubtest.Repo{Owner: "acme", Name: ".github", Public: true})
	})
	is("no commits", "")
	put := func(file, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(s.person.Dir, filepath.Dir(file)), 0o755); err != nil {
			t.Fatal(err)
		}
		s.commit(file, text)
		s.git("push", "--quiet", bare, "HEAD:main")
	}
	put("profile/README.md", "hello\n")
	is("no template", "")
	put("docs/Pull_Request_Template.md", "docs\n")
	is("in docs", "docs\n")
	put("PULL_REQUEST_TEMPLATE.txt", "root\n")
	is("in the root", "root\n")
	put(".github/pull_request_template.md", "github\n")
	is("in .github", "github\n")
	s.Edit(func(d *githubtest.Data) { d.Repos[1].Public, d.Repos[1].Members = false, []string{"author"} })
	is("not public", "")
	s.Edit(func(d *githubtest.Data) { d.Repos[1].Public = true })
	put(".github/pull_request_template.md", strings.Repeat("x", templateMost+1))
	is("larger than a pull request", "")
	s.Edit(func(d *githubtest.Data) {
		d.Failures = []githubtest.Failure{{On: "Folder", Status: 403, Body: `{"message": "Resource not accessible by integration"}`}}
	})
	is("none to see", "")
	c2, _ := answers(t, "500 x", "500 x", "500 x", "500 x")
	if _, err := c2.PullTemplate(ctx, "acme"); err == nil {
		t.Error("a server that is down has no template")
	}
}

func TestChecks(t *testing.T) {
	s := newSite(t)
	ctx := context.Background()
	p := s.open()
	read := func(checks ...githubtest.Check) *forge.Pull {
		t.Helper()
		s.Edit(func(d *githubtest.Data) {
			d.Repos[0].Required = []string{"test"}
			d.Repos[0].Checks["*"] = checks
		})
		got, err := s.as("author").Pull(ctx, app, p.Number)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); got.Checks.State != forge.None || got.Mergeable != forge.Blocked {
		t.Errorf("no checks: %+v", got)
	}
	got := read(githubtest.Check{Name: "test", State: "success"}, githubtest.Check{Name: "ci/x", State: "pending", Status: true})
	if got.Checks.State != forge.Running {
		t.Errorf("a check that runs: %+v", got.Checks)
	}
	// What failed is told once all of them ended.
	got = read(githubtest.Check{Name: "test", State: "failure", Says: "2 tests failed"}, githubtest.Check{Name: "lint", State: "pending"})
	if got.Checks.State != forge.Running {
		t.Errorf("one failed, and one runs: %+v", got.Checks)
	}
	got = read(githubtest.Check{Name: "test", State: "failure", Says: "2 tests failed"}, githubtest.Check{Name: "lint", State: "skipped"},
		githubtest.Check{Name: "old", State: "timed_out"})
	want := []forge.Check{
		{Name: "test", State: forge.Failed, Required: true, Says: "2 tests failed", URL: "https://ci.example.invalid/test"},
		{Name: "old", State: forge.Failed, Says: "timed out", URL: "https://ci.example.invalid/old"},
	}
	if got.Checks.State != forge.Failed || !reflect.DeepEqual(got.Checks.Failed(), want) {
		t.Errorf("failed: %+v", got.Checks)
	}
	if got = read(githubtest.Check{Name: "test", State: "success"}, githubtest.Check{Name: "x", State: "neutral"}); got.Checks.State != forge.Passed {
		t.Errorf("passed: %+v", got.Checks)
	}
}

// answers are a server that gives each answer once.
func answers(t *testing.T, bodies ...string) (*Client, *int) {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n >= len(bodies) {
			t.Errorf("call %d", n+1)
			return
		}
		status, body, _ := strings.Cut(bodies[n], " ")
		n++
		head, rest, ok := strings.Cut(status, "|")
		if ok {
			for _, kv := range strings.Split(rest, "|") {
				k, v, _ := strings.Cut(kv, "=")
				w.Header().Set(k, v)
			}
		}
		code := map[string]int{"200": 200, "401": 401, "403": 403, "404": 404, "422": 422, "429": 429, "502": 502}[head]
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Client{URL: srv.URL, sleep: func(context.Context, time.Duration) error { return nil }, now: func() time.Time { return time.Unix(1000, 0) }}, &n
}

// A token that cannot read the runs of checks gets what it can.
func TestChecksThatCannotBeRead(t *testing.T) {
	const pull = `200 {"data": {"repository": {"pullRequest": {"id": "PR", "number": 1, "state": "OPEN", "mergeStateStatus": "CLEAN",
		"commits": {"nodes": [{"commit": {"oid": "abc", "statusCheckRollup": ROLLUP}}]}}}},
		"errors": [{"type": "FORBIDDEN", "path": ["repository", "pullRequest", "commits", "nodes", 0, "commit", "statusCheckRollup", "contexts", "nodes", 0],
		"message": "Resource not accessible by personal access token"}]}`
	c, _ := answers(t, strings.ReplaceAll(pull, "ROLLUP", `{"state": "FAILURE", "contexts": {"nodes": [null], "pageInfo": {"hasNextPage": false}}}`))
	p, err := c.Pull(context.Background(), app, 1)
	if err != nil || p.Checks.State != forge.Failed || len(p.Checks.List) != 0 || p.Head != "abc" {
		t.Errorf("got %+v, %v", p, err)
	}
	c, _ = answers(t, strings.ReplaceAll(pull, "ROLLUP", "null"))
	if _, err = c.Pull(context.Background(), app, 1); !errors.Is(err, forge.ErrRefused) || !strings.Contains(err.Error(), "cannot read the checks of acme/app") {
		t.Errorf("no checks at all: %v", err)
	}
}

func TestTalkReviewAndMerge(t *testing.T) {
	s := newSite(t)
	ctx := context.Background()
	p := s.open()
	author, reviewer := s.as("author"), s.as("reviewer")
	err := author.Review(ctx, p, forge.NewReview{Commit: p.Head, Approve: true})
	if !errors.Is(err, forge.ErrRefused) || !strings.Contains(err.Error(), "own pull request") {
		t.Errorf("a review of one's own: %v", err)
	}
	in := forge.NewReview{Commit: p.Head, Body: "One thing.", Comments: []forge.LineComment{{Path: "a.txt", Line: 10, Body: "Why?"}, {Path: "a.txt", Line: 10, Left: true, Body: "Was fine."}}}
	if err := reviewer.Review(ctx, p, in); err != nil {
		t.Fatal(err)
	}
	outside := forge.NewReview{Commit: p.Head, Body: "x", Comments: []forge.LineComment{{Path: "a.txt", Line: 20, Body: "Out."}}}
	if err := reviewer.Review(ctx, p, outside); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("a line out of the diff: %v", err)
	}
	s.Edit(func(d *githubtest.Data) {
		pull := d.Repos[0].Pulls[0]
		pull.Comments = append(pull.Comments, &githubtest.Comment{Author: "stranger", Body: "Me too."}, &githubtest.Comment{Body: "From a ghost."})
		pull.Reviews = append(pull.Reviews, &githubtest.Review{State: "PENDING"}, &githubtest.Review{State: "COMMENTED", Comment: githubtest.Comment{Author: "flow[bot]", Body: "beep"}})
	})
	talk, err := author.Talk(ctx, app, p.Number)
	if err != nil {
		t.Fatal(err)
	}
	if len(talk.Reviews) != 2 || talk.Reviews[0].Verdict != "changes_requested" || !talk.Reviews[0].Member || talk.Reviews[0].Commit != p.Head ||
		talk.Reviews[0].Author != "reviewer" || talk.Reviews[1].Author != "flow[bot]" || talk.Reviews[1].Member {
		t.Errorf("reviews %+v", talk.Reviews)
	}
	if len(talk.Comments) != 2 || talk.Comments[0].Author != "stranger" || talk.Comments[0].Member || talk.Comments[1].Author != "" {
		t.Errorf("comments %+v", talk.Comments)
	}
	if len(talk.Threads) != 2 || talk.Threads[0].Path != "a.txt" || talk.Threads[0].Line != 10 || talk.Threads[0].By().Body != "Why?" {
		t.Fatalf("threads %+v", talk.Threads)
	}
	if err := author.Reply(ctx, talk.Threads[0].ID, "Because."); err != nil {
		t.Fatal(err)
	}
	if err := reviewer.Resolve(ctx, talk.Threads[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := reviewer.Resolve(ctx, "PRRT_none"); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("a thread that is not there: %v", err)
	}
	if talk, err = author.Talk(ctx, app, p.Number); err != nil || !talk.Threads[0].Resolved || talk.Threads[0].Comments[1].Body != "Because." {
		t.Errorf("threads %+v, %v", talk, err)
	}

	s.Edit(func(d *githubtest.Data) { d.Repos[0].Approvals = 1 })
	if p, err = author.Pull(ctx, app, p.Number); err != nil || p.Mergeable != forge.Blocked || p.Decision != forge.WantsChanges {
		t.Errorf("after the review: %+v, %v", p, err)
	}
	if err := reviewer.Review(ctx, p, forge.NewReview{Commit: p.Head, Approve: true}); err != nil {
		t.Fatal(err)
	}
	if p, err = author.Pull(ctx, app, p.Number); err != nil || p.Mergeable != forge.Clean || p.Decision != forge.Approved {
		t.Errorf("after the approval: %+v, %v", p, err)
	}
	if err := author.Merge(ctx, p, forge.Merge{Method: "squash", Head: s.git("rev-parse", "HEAD~1"), Title: "x"}); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("a merge of another commit: %v", err)
	}
	if err := author.Merge(ctx, p, forge.Merge{Method: "squash", Head: p.Head, Title: "fix: x (#1)", Body: "why"}); err != nil {
		t.Fatal(err)
	}
	s.git("fetch", "--quiet", "origin")
	if got := s.git("log", "-1", "--format=%an|%B", "origin/main"); got != "author|fix: x (#1)\n\nwhy" {
		t.Errorf("merged as %q", got)
	}
	if p, err = author.Find(ctx, app, "fix/x"); err != nil || p.State != forge.Merged {
		t.Errorf("after the merge: %+v, %v", p, err)
	}
}

func TestMergeStates(t *testing.T) {
	s := newSite(t)
	ctx := context.Background()
	p := s.open()
	state := func(edit func(r *githubtest.Repo)) forge.Mergeable {
		t.Helper()
		s.Edit(func(d *githubtest.Data) { edit(d.Repos[0]) })
		got, err := s.as("author").Pull(ctx, app, p.Number)
		if err != nil {
			t.Fatal(err)
		}
		return got.Mergeable
	}
	if got := state(func(r *githubtest.Repo) { r.Pulls[0].Unknown = 1 }); got != forge.Unknown {
		t.Errorf("got %s", got)
	}
	if got := state(func(r *githubtest.Repo) { r.Pulls[0].Draft = true }); got != forge.Blocked {
		t.Errorf("a draft is %s", got)
	}
	if got := state(func(r *githubtest.Repo) {
		r.Pulls[0].Draft = false
		r.Checks["*"] = []githubtest.Check{{Name: "lint", State: "failure"}}
	}); got != forge.Unstable {
		t.Errorf("with a check that failed, %s", got)
	}
	s.git("switch", "--quiet", "main")
	s.commit("b.txt", "b\n")
	s.git("push", "--quiet", "origin", "main")
	if got := state(func(r *githubtest.Repo) { r.Strict, r.Checks = true, map[string][]githubtest.Check{} }); got != forge.Behind {
		t.Errorf("behind its base, %s", got)
	}
	s.commit("a.txt", "other\n")
	s.git("push", "--quiet", "origin", "main")
	if got := state(func(*githubtest.Repo) {}); got != forge.Dirty {
		t.Errorf("with a conflict, %s", got)
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	const ok = `200 {"data": {"viewer": {"login": "ann"}}}`
	for _, tt := range []struct {
		name    string
		answers []string
		calls   int
		err     string
		refused bool
	}{
		{"a token that is wrong", []string{`401 {"message": "Bad credentials"}`}, 1, "github: HTTP 401: Bad credentials", true},
		{"a server that is down for a moment", []string{"502 x", "502 x", ok}, 3, "", false},
		{"a server that stays down", []string{"502 x", "502 x", "502 x", "502 x"}, 4, "github: HTTP 502: x", false},
		{"a limit that is over soon", []string{"403|Retry-After=30 {}", ok}, 2, "", false},
		{"a limit that is over late", []string{`403|X-RateLimit-Remaining=0|X-RateLimit-Reset=4600 {"message": "API rate limit exceeded"}`}, 1,
			"github: HTTP 403: API rate limit exceeded", false},
		{"a limit of GraphQL", []string{`200|X-RateLimit-Remaining=0|X-RateLimit-Reset=1010 {"errors": [{"type": "RATE_LIMITED", "message": "API rate limit exceeded"}]}`, ok}, 2, "", false},
		{"a token without the scope", []string{`200 {"errors": [{"type": "INSUFFICIENT_SCOPES", "message": "Your token has not been granted the required scopes"}]}`}, 1,
			"github: INSUFFICIENT_SCOPES: Your token has not been granted the required scopes", true},
		{"no right to it", []string{`403 {"message": "Resource not accessible by integration"}`}, 1, "github: HTTP 403: Resource not accessible by integration", true},
	} {
		c, n := answers(t, tt.answers...)
		_, err := c.Viewer(ctx)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tt.err || *n != tt.calls || errors.Is(err, forge.ErrRefused) != tt.refused {
			t.Errorf("%s: %q after %d calls, refused %v", tt.name, got, *n, errors.Is(err, forge.ErrRefused))
		}
	}
	// A change may have been made when its answer is lost.
	c, n := answers(t, "502 x")
	if err := c.Resolve(ctx, "x"); err == nil || *n != 1 {
		t.Errorf("a change that failed was made again: %v, %d", err, *n)
	}
	c, n = answers(t, "429|Retry-After=1 {}", `200 {"data": {}}`)
	if err := c.Resolve(ctx, "x"); err != nil || *n != 2 {
		t.Errorf("a change that a limit refused: %v, %d", err, *n)
	}
}

func TestAppToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if r.URL.Path != "/app/installations/456/access_tokens" || r.Method != http.MethodPost || len(parts) != 3 {
			http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
			return
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
			http.Error(w, `{"message": "A JSON web token could not be decoded"}`, http.StatusUnauthorized)
			return
		}
		var claims map[string]int64
		b, _ := base64.RawURLEncoding.DecodeString(parts[1])
		if err := json.Unmarshal(b, &claims); err != nil || claims["iss"] != 123 || claims["iat"] != now.Unix()-60 || claims["exp"] != now.Unix()+480 {
			t.Errorf("claims %s", b)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token": "ghs_abc", "expires_at": "2026-01-01T00:00:00Z", "permissions": {"contents": "write"}}`))
	}))
	defer srv.Close()
	one := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	eight := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	for _, text := range []string{one, eight, strings.ReplaceAll(one, "\n", `\n`)} {
		a := App{URL: srv.URL, ID: 123, Key: text, now: func() time.Time { return now }}
		if token, err := a.Token(context.Background(), 456); err != nil || token.Text != "ghs_abc" || token.Permissions["contents"] != "write" {
			t.Errorf("token %v, %v", token, err)
		}
	}
	a := App{URL: srv.URL, ID: 123, Key: one, now: func() time.Time { return now }}
	if _, err := a.Token(context.Background(), 1); !errors.Is(err, forge.ErrRefused) {
		t.Errorf("another installation: %v", err)
	}
	a.Key = "no key"
	if _, err := a.Token(context.Background(), 456); err == nil || strings.Contains(err.Error(), "no key") {
		t.Errorf("a key that is none: %v", err)
	}
}

// The names of the queries are what the fake knows them by.
func TestCalls(t *testing.T) {
	s := newSite(t)
	s.open()
	if calls := s.Data().Calls; !slices.Equal(calls, []string{"Repository", "Open"}) {
		t.Errorf("calls %v", calls)
	}
}
