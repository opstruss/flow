package plugin

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/forge/github/githubtest"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
)

// units is a workspace whose setup units are planned and brought up, with
// what OpsTruss keeps of each.
type units struct {
	*change
	state map[string]map[string]any
}

func newUnits(t *testing.T) *units {
	t.Helper()
	u := &units{change: newChange(t), state: map[string]map[string]any{}}
	for _, name := range []string{"tracker", "identities"} {
		delete(u.in, name)
	}
	u.linear.Edit(func(d *lineartest.Data) { *d = lineartest.Fresh("ENG") })
	return u
}

// given gives the unit its inputs, its state, and the files that it writes.
func (u *units) given(plugin, name string) (plan, result string) {
	u.t.Helper()
	dir := u.t.TempDir()
	u.in["name"] = name
	for variable, file := range map[string]string{"OPSTRUSS_STATE": "state", "OPSTRUSS_PLAN": "plan", "OPSTRUSS_RESULT": "result"} {
		u.t.Setenv(variable, filepath.Join(dir, file))
	}
	b, err := json.Marshal(map[string]any{"inputs": map[string]any{}, "outputs": u.state[plugin+name]})
	if err != nil {
		u.t.Fatal(err)
	}
	put(u.t, filepath.Join(dir, "state"), string(b))
	return filepath.Join(dir, "plan"), filepath.Join(dir, "result")
}

// plan plans a unit: what it changes, the log, and the digest.
func (u *units) plan(plugin, name string) (changes []string, log, digest string) {
	u.t.Helper()
	file, _ := u.given(plugin, name)
	u.t.Setenv("OPSTRUSS_DIGEST", "")
	log, code := u.taskOf(plugin, "plan", nil, nil)
	if code != 0 {
		u.t.Fatalf("plan of %s %s: %s", plugin, name, log)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		u.t.Fatal(err)
	}
	var p struct {
		Changes []map[string]string `json:"changes"`
		Outputs []string            `json:"outputs"`
		Digest  string              `json:"digest"`
		Exact   bool                `json:"exact"`
	}
	if err := json.Unmarshal(b, &p, json.RejectUnknownMembers(true)); err != nil || !p.Exact || p.Outputs == nil || p.Changes == nil || !strings.HasPrefix(p.Digest, "sha256:") {
		u.t.Fatalf("plan of %s: %v: %s", plugin, err, b)
	}
	for _, c := range p.Changes {
		changes = append(changes, c["action"]+" "+c["resource"])
	}
	return changes, log, p.Digest
}

// up plans a unit, and brings it up as planned.
func (u *units) up(plugin, name string) (changes []string, log string) {
	u.t.Helper()
	changes, _, digest := u.plan(plugin, name)
	_, result := u.given(plugin, name)
	u.t.Setenv("OPSTRUSS_DIGEST", digest)
	out := map[string]any{}
	log, code := u.taskOf(plugin, "up", nil, &out)
	if code != 0 {
		u.t.Fatalf("up of %s %s: %s", plugin, name, log)
	}
	u.state[plugin+name] = out
	if b, err := os.ReadFile(result); err != nil || string(b) != fmt.Sprintf(`{"changed": %t}`, len(changes) > 0) {
		u.t.Errorf("result of %s: %s, %v", plugin, b, err)
	}
	for _, c := range changes {
		if !strings.Contains(log, c+"\n") {
			u.t.Errorf("up of %s does not tell %q: %s", plugin, c, log)
		}
	}
	if again, _, _ := u.plan(plugin, name); len(again) > 0 {
		u.t.Errorf("changes after up of %s: %q", plugin, again)
	}
	return changes, log
}

// refused is why a unit cannot be planned, nor brought up.
func (u *units) refused(plugin, name string) string {
	u.t.Helper()
	u.given(plugin, name)
	u.t.Setenv("OPSTRUSS_DIGEST", "")
	log, code := u.taskOf(plugin, "plan", nil, nil)
	if code == 0 {
		u.t.Fatalf("plan of %s %s went well: %s", plugin, name, log)
	}
	if again, code := u.taskOf(plugin, "up", nil, nil); code == 0 || again != log {
		u.t.Errorf("up of %s %s: %s; plan: %s", plugin, name, again, log)
	}
	return log
}

// testKey is the private key of an app.
func testKey(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func contain(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("no %q in %s", p, text)
		}
	}
}

// The outputs of the unit tracker are what the tasks of the flow read.
func TestUnitTracker(t *testing.T) {
	u := newUnits(t)
	changes, _ := u.up("tracker", "")
	if len(changes) != 10+3+9 || changes[0] != "create state Inbox" {
		t.Errorf("changes %q", changes)
	}
	out := u.state["tracker"]
	if out["digest"] != u.cfg.Digest(config.UnitTracker, "") || out["team"] != "team-eng" {
		t.Errorf("outputs %v", out)
	}
	u.in["tracker"] = out
	u.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "Inbox", "flow:run", "type:bug") })
	if _, log, code := u.tick.run(); code != 0 || !strings.Contains(log, "hold plan: opstruss-flow.yaml changed since opstruss up applied it (repos.catalog") {
		// The other units are not up.
		t.Errorf("dispatch: %d %s", code, log)
	}

	// What is to be changed is not what was planned any more.
	u.linear.Edit(func(d *lineartest.Data) { d.Labels[0].Name = "other" })
	_, _, digest := u.plan("tracker", "")
	u.linear.Edit(func(d *lineartest.Data) { d.Labels[0].Name = "another"; d.States[0].Position = 7 })
	u.given("tracker", "")
	u.t.Setenv("OPSTRUSS_DIGEST", digest)
	if log, code := u.taskOf("tracker", "up", nil, nil); code == 0 || !strings.Contains(log, "not what was planned any more") {
		t.Errorf("up: %d %s", code, log)
	}

	// The key that sets the team up may be another one.
	u.in["credentials"] = map[string]string{"linear": "lin_api_wrong", "admin": lineartest.Key}
	contain(t, u.refused("tracker", ""), "AUTHENTICATION_ERROR")
	u.cfg.Identities["owner"] = &config.Identity{Kind: "linear", Secret: "admin"}
	u.cfg.Tracker.SetupIdentity = "owner"
	u.config()
	u.up("tracker", "")
	u.cfg.Identities["owner"] = &config.Identity{Kind: "linear-app", Secret: "admin", ClientID: "x"}
	u.config()
	contain(t, u.refused("tracker", ""), "the identity owner is of kind linear-app, which this version does not use yet")
	delete(u.in, "credentials")
	u.cfg.Tracker.SetupIdentity = ""
	u.config()
	contain(t, u.refused("tracker", ""), "no secret linear in credentials of the unit flow in opstruss.yaml")
}

// An identity is who its credential says, and has access to what the file
// has it do.
func TestUnitIdentity(t *testing.T) {
	u := newUnits(t)
	// Pushes are asked for over HTTP.
	var asked []string
	says := map[string]int{}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, token, _ := r.BasicAuth()
		asked = append(asked, token+" "+r.URL.String())
		if code := says[token]; code != 0 {
			http.Error(w, "Write access to repository not granted.", code)
		}
	}))
	t.Cleanup(remote.Close)
	old := remoteURL
	remoteURL = func(url string) string {
		owner, name, _ := config.ParseRepoURL(url)
		return remote.URL + "/" + owner + "/" + name + ".git"
	}
	t.Cleanup(func() { remoteURL = old })

	for name, want := range map[string]map[string]any{
		"coder-bot": {"login": "coder-bot", "email": "1+coder-bot@users.noreply.github.com"},
		"second":    {"login": "second", "email": "3+second@users.noreply.github.com"},
	} {
		if changes, _ := u.up("identity", name); len(changes) > 0 {
			t.Errorf("%s: %q", name, changes)
		}
		want["digest"] = u.cfg.Digest(config.UnitIdentity, name)
		if got := u.state["identity"+name]; !maps.Equal(got, want) {
			t.Errorf("%s: %v", name, got)
		}
	}
	slices.Sort(asked)
	if got := slices.Compact(asked); !slices.Equal(got, []string{authorToken + " /acme/app.git/info/refs?service=git-receive-pack",
		authorToken + " /acme/catalog.git/info/refs?service=git-receive-pack"}) {
		t.Errorf("asked for %q", got)
	}

	// The account of the credential is another one.
	u.gh.Edit(func(d *githubtest.Data) {
		d.Logins[reviewerToken] = "third"
		for _, r := range d.Repos {
			r.Members = append(r.Members, "third")
		}
	})
	changes, _ := u.up("identity", "second")
	if !slices.Equal(changes, []string{"update login: third"}) {
		t.Errorf("changes %q", changes)
	}

	// Access that lacks is told all at once.
	says[authorToken] = http.StatusForbidden
	u.gh.Edit(func(d *githubtest.Data) {
		d.Repos[0].Members, d.Repos[1].Members = []string{"first"}, []string{"coder-bot"}
	})
	log := u.refused("identity", "coder-bot")
	contain(t, log, "the identity coder-bot, the author of the file, is the account coder-bot, which lacks access: ", "\n- acme/app: ", "\n- acme/catalog: ",
		"NOT_FOUND: Could not resolve to a Repository", "no access to push: HTTP 403: Write access to repository not granted.")
	// A server that is down says nothing of access.
	says[authorToken] = http.StatusBadGateway
	u.gh.Edit(func(d *githubtest.Data) { d.Repos[0].Members = []string{"coder-bot"} })
	if log := u.refused("identity", "coder-bot"); strings.Contains(log, "lacks access") || !strings.Contains(log, "HTTP 502") {
		t.Errorf("a server that is down: %s", log)
	}
	u.gh.Edit(func(d *githubtest.Data) { delete(d.Logins, authorToken) })
	contain(t, u.refused("identity", "coder-bot"), "the identity coder-bot, whose credential is the secret coder_key: github: HTTP 401: Bad credentials")

	// An app has a token for each call, which says what it may do.
	says[authorToken] = 0
	app := u.cfg.Identities["coder-bot"]
	app.Kind, app.AppID, app.InstallationID = "github-app", 123, 456
	u.config()
	u.in["credentials"] = map[string]string{"coder_key": testKey(t)}
	perms := map[string]string{"contents": "read", "metadata": "read"}
	u.gh.Edit(func(d *githubtest.Data) {
		d.Logins["ghs_app"] = "coder[bot]"
		d.Apps = map[string]githubtest.Installation{"456": {Token: "ghs_app", Permissions: perms}}
		for _, r := range d.Repos {
			r.Members = []string{"coder[bot]"}
		}
	})
	contain(t, u.refused("identity", "coder-bot"), "\n- the installation of its app lacks the permission pull_requests: write", "lacks the permission contents: write")
	perms["contents"], perms["pull_requests"] = "write", "write"
	u.up("identity", "coder-bot")
	if got := u.state["identitycoder-bot"]; got["login"] != "coder[bot]" || got["email"] != "1+coder[bot]@users.noreply.github.com" {
		t.Errorf("app: %v", got)
	}
	u.gh.Edit(func(d *githubtest.Data) { d.Apps = nil })
	contain(t, u.refused("identity", "coder-bot"), "the identity coder-bot: github: HTTP 404: Not Found")

	// One that does nothing in the file needs its credential alone.
	u.cfg.Identities["other"] = &config.Identity{Kind: "github", Secret: "gh_second"}
	u.config()
	u.in["credentials"] = map[string]string{"gh_second": reviewerToken, "linear": lineartest.Key}
	u.up("identity", "other")

	// Those of the tracker see the team, when the tracker uses them.
	u.cfg.Identities["tracker"] = &config.Identity{Kind: "linear", Secret: "linear"}
	u.config()
	u.up("identity", "tracker")
	if got := u.state["identitytracker"]; got["login"] != "owner" || got["email"] != "" {
		t.Errorf("tracker: %v", got)
	}
	u.cfg.Tracker.Identity = "tracker"
	u.config()
	u.up("identity", "tracker")
	u.linear.Edit(func(d *lineartest.Data) { d.Team.Key = "OPS" })
	contain(t, u.refused("identity", "tracker"), "the identity tracker: the API key sees no team ENG in Linear; it sees OPS")
	contain(t, u.refused("identity", "none"), `no identity "none"`)
}

// A repository is cloned, and what GitHub says of it is kept.
func TestUnitRepo(t *testing.T) {
	u := newUnits(t)
	dir := u.dirs().CloneDir(u.cfg, "source")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	changes, _ := u.up("repo", "source")
	if !slices.Equal(changes, []string{"create clone of acme/app"}) {
		t.Errorf("changes %q", changes)
	}
	out := u.state["reposource"]
	if want := (map[string]any{"digest": u.cfg.Digest(config.UnitRepo, "source"), "path": dir, "default_branch": "main", "visibility": "private", "pull_template": ""}); !maps.Equal(out, want) {
		t.Errorf("outputs %v", out)
	}
	if got := u.run(dir, "rev-parse", "--verify", "refs/remotes/origin/main"); len(got) != 40 {
		t.Errorf("main is %s", got)
	}

	// What GitHub says changes, as does the template of the owner.
	u.push("", ".github", map[string]string{"pull_request_template.md": "root\n", "docs/PULL_REQUEST_TEMPLATE.md": "docs\n"})
	u.gh.Edit(func(d *githubtest.Data) {
		d.Repo("acme", "app").Public = true
		d.Repos = append(d.Repos, &githubtest.Repo{Owner: "acme", Name: ".github", Public: true})
	})
	changes, log := u.up("repo", "source")
	if !slices.Equal(changes, []string{"update visibility: public", "update the template of pull requests of acme"}) || strings.Contains(log, "templates") {
		t.Errorf("changes %q, log %s", changes, log)
	}
	if out := u.state["reposource"]; out["pull_template"] != "root\n" || out["visibility"] != "public" {
		t.Errorf("outputs %v", out)
	}
	// One that is not public is for its own repository alone.
	u.gh.Edit(func(d *githubtest.Data) {
		d.Repo("acme", ".github").Public, d.Repo("acme", ".github").Members = false, []string{"coder-bot"}
	})
	if changes, _ := u.up("repo", "source"); !slices.Equal(changes, []string{"update the template of pull requests of acme"}) {
		t.Errorf("changes %q", changes)
	}

	// Several templates are told, when they are for no type.
	u.push("main", "app", map[string]string{".github/PULL_REQUEST_TEMPLATE/bug.md": "bug\n", ".github/PULL_REQUEST_TEMPLATE/feat.md": "feat\n"})
	_, log = u.up("repo", "source")
	contain(t, log, "acme/app has the templates of pull requests .github/PULL_REQUEST_TEMPLATE/bug.md, .github/PULL_REQUEST_TEMPLATE/feat.md, "+
		"and none is named for the types chore, docs, refactor, which get none: write one of them as repos.source.pr_template, or name them for types")
	u.cfg.Repos["source"].PRTemplate = ".github/PULL_REQUEST_TEMPLATE/bug.md"
	u.config()
	if _, log := u.up("repo", "source"); strings.Contains(log, "templates") {
		t.Errorf("log %s", log)
	}

	// Its address is another one.
	u.run(dir, "config", "remote.origin.url", "elsewhere")
	if changes, _ := u.up("repo", "source"); !slices.Equal(changes, []string{"update clone: origin " + u.bare("https://github.com/acme/app")}) {
		t.Errorf("changes %q", changes)
	}

	// What cannot be.
	u.cfg.Repos["source"].Base = "trunk"
	u.config()
	contain(t, u.refused("repo", "source"), "acme/app has no branch trunk, which repos.source.base names")
	u.cfg.Repos["source"].Base = ""
	u.config()
	u.up("repo", "source")
	u.gh.Edit(func(d *githubtest.Data) { d.Repo("acme", "app").Archived = true })
	contain(t, u.refused("repo", "source"), "acme/app is archived: nothing can be pushed to it")
	u.gh.Edit(func(d *githubtest.Data) { d.Repos = d.Repos[:0] })
	contain(t, u.refused("repo", "source"), "acme/app, as the identity coder-bot: github: NOT_FOUND")
	u.gh.Edit(func(d *githubtest.Data) {
		u.run("", "init", "--quiet", "--bare", "--initial-branch=main", filepath.Join(u.site, "git", "acme", "empty.git"))
		d.Repos = append(d.Repos, &githubtest.Repo{Owner: "acme", Name: "empty", Public: true})
	})
	u.cfg.Repos["source"].URL = "https://github.com/acme/empty.git"
	u.config()
	contain(t, u.refused("repo", "source"), "acme/empty has no commits: push a first one")
}

// A clone that a person has is used, when it is one of the repository.
func TestUnitRepoPath(t *testing.T) {
	u := newUnits(t)
	root := u.root
	repo := u.cfg.Repos["source"]
	repo.Path = "repos/app"
	u.config()
	dir := filepath.Join(root, "repos", "app")
	contain(t, u.refused("repo", "source"), dir+", which repos.source.path names, is not there: clone https://github.com/acme/app.git there, or leave path out")
	u.run(root, "init", "--quiet")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	contain(t, u.refused("repo", "source"), dir+", which repos.source.path names, is no clone, but a folder in the one at "+root)
	u.run("", "clone", "--quiet", u.bare(repo.URL), dir)
	before := u.run(dir, "rev-parse", "HEAD")
	u.run(dir, "remote", "set-url", "origin", "git@github.com:other/app.git")
	contain(t, u.refused("repo", "source"), "is a clone of other/app, and its branches of origin would become those of acme/app: clone that one")
	u.run(dir, "remote", "set-url", "origin", "git@github.com:Acme/App.git")
	u.push("main", "app", map[string]string{"new.txt": "new\n"})
	if changes, _ := u.up("repo", "source"); len(changes) > 0 {
		t.Errorf("changes %q", changes)
	}
	if out := u.state["reposource"]; out["path"] != dir {
		t.Errorf("outputs %v", out)
	}
	// Its files stay as they are.
	if got := u.run(dir, "rev-parse", "HEAD"); got != before || u.run(dir, "status", "--porcelain") != "" {
		t.Errorf("HEAD is %s, was %s", got, before)
	}
	if got := u.run(dir, "rev-parse", "refs/remotes/origin/main"); got == before {
		t.Error("the branches of origin are not up to date")
	}
	// A folder that holds no clone, and is in none.
	repo.Path = t.TempDir()
	u.config()
	contain(t, u.refused("repo", "source"), "is no clone: git rev-parse: fatal: not a git repository")
}

// The skills of spec-kit come from specify.
func TestUnitSkill(t *testing.T) {
	u := newUnits(t)
	delete(u.in, "name")
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	contain(t, u.refused("skill", ""), "specify, which sets them up, is not in PATH: install it, as https://github.com/github/spec-kit says")
	bin := t.TempDir()
	put(t, filepath.Join(bin, "specify"), `#!/bin/sh
echo "$*" >> calls
case $1 in init) kind=claude; mkdir -p .specify/scripts/bash .specify/templates
touch .specify/scripts/bash/common.sh .specify/templates/spec-template.md .specify/templates/plan-template.md .specify/templates/tasks-template.md;;
*) kind=$3;; esac
dir=.claude; [ $kind = claude ] || dir=.agents
for s in specify plan tasks implement; do mkdir -p $dir/skills/speckit-$s; touch $dir/skills/speckit-$s/SKILL.md; done
echo '{"version": "1.4.5", "installed_integrations": ["claude", "codex"]}' > .specify/integration.json
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	changes, _ := u.up("skill", "")
	if !slices.Equal(changes, []string{"create spec-kit for claude", "create spec-kit for codex"}) {
		t.Errorf("changes %q", changes)
	}
	if out, want := u.state["skill"], (map[string]any{"digest": u.cfg.Digest(config.UnitSkill, ""), "version": "1.4.5"}); !maps.Equal(out, want) {
		t.Errorf("outputs %v", out)
	}
	if b, err := os.ReadFile(filepath.Join(u.root, "calls")); err != nil || string(b) != "init --here --force --non-interactive --ignore-agent-tools --script sh --integration claude\n"+
		"integration install codex --script sh\n" {
		t.Errorf("calls %s, %v", b, err)
	}
	// A person has another version set up.
	put(t, filepath.Join(u.root, ".specify/integration.json"), `{"version": "1.5.0", "installed_integrations": ["claude", "codex"]}`)
	if changes, _ := u.up("skill", ""); !slices.Equal(changes, []string{"update version: 1.5.0"}) {
		t.Errorf("changes %q", changes)
	}
}
