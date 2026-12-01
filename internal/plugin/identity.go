package plugin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/forge"
	"github.com/opstruss/flow/internal/forge/github"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/setup"
	"github.com/opstruss/flow/internal/tracker/linear"
)

// identityOut are the outputs of the unit identity.
type identityOut struct {
	Digest string `json:"digest"`
	account
}

// lookIdentity checks an identity: its credential, its account, and that it
// has the access that the file needs it to have. There is nothing to change
// but what the unit knows of the account.
func lookIdentity(ctx context.Context, c *Call) (*setup.Plan, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	var name string
	var last identityOut
	if err := c.input("name", &name); err != nil {
		return nil, err
	}
	if err := c.last(&last); err != nil {
		return nil, err
	}
	id := cfg.Identities[name]
	if id == nil {
		return nil, fmt.Errorf("no identity %q", name)
	}
	var now account
	if id.Forge() {
		now, err = c.forgeAccount(ctx, cfg, name)
	} else {
		now, err = c.trackerAccount(ctx, cfg, name)
	}
	if err != nil {
		return nil, err
	}
	p := &setup.Plan{}
	if last.Digest != "" && last.Login != now.Login {
		p.Changes = append(p.Changes, setup.Change{Action: setup.Update, Resource: "login: " + now.Login, To: now})
	} else if last.Digest != "" && last.Email != now.Email {
		p.Changes = append(p.Changes, setup.Change{Action: setup.Update, Resource: "email: " + now.Email, To: now})
	}
	p.Apply = func(_ context.Context, tell func(setup.Change)) (any, error) {
		for _, ch := range p.Changes {
			tell(ch)
		}
		return identityOut{Digest: cfg.Digest(config.UnitIdentity, name), account: now}, nil
	}
	return p, nil
}

// forgeAccount reads the account of an identity of the forge, and checks
// that it has access to every repository: to push, for one that writes code
// or merges.
func (c *Call) forgeAccount(ctx context.Context, cfg *config.Config, name string) (account, error) {
	token, err := c.tokenOf(ctx, cfg, name)
	if err != nil {
		return account{}, err
	}
	f := &github.Client{URL: githubURL, Token: token.Text}
	who, err := f.Viewer(ctx)
	if err != nil {
		return account{}, fmt.Errorf("the identity %s, whose credential is the secret %s: %w", name, cfg.Identities[name].Secret, err)
	}
	now := account{Login: who.Login, Email: github.Email(who)}
	acts := cfg.Acts(name)
	if len(acts) == 0 {
		return now, nil
	}
	var problems setup.Problems
	pushes := slices.Contains(acts, "author") || slices.Contains(acts, "merger")
	needs := []string{"pull_requests"}
	if pushes {
		needs = append(needs, "contents")
	}
	for _, p := range needs {
		if has := token.Permissions[p]; token.Permissions != nil && has != "write" && has != "admin" {
			problems = append(problems, fmt.Sprintf("the installation of its app lacks the permission %s: write", p))
		}
	}
	for _, repo := range slices.Sorted(maps.Keys(cfg.Repos)) {
		at, err := forgeRepo(cfg, repo)
		if err != nil {
			return account{}, err
		}
		_, err = f.Repository(ctx, at, "")
		if err == nil && pushes {
			// In tests a repository may be a folder.
			if url := remoteURL(cfg.Repos[repo].URL); strings.HasPrefix(url, "http") {
				err = git.CanPush(ctx, url, token.Text)
			}
		}
		switch {
		case errors.Is(err, forge.ErrRefused), errors.Is(err, git.ErrNoPush):
			problems = append(problems, fmt.Sprintf("%s: %v", at, err))
		case err != nil:
			return account{}, fmt.Errorf("%s: %w", at, err)
		}
	}
	if len(problems) > 0 {
		return account{}, fmt.Errorf("the identity %s, the %s of the file, is the account %s, which lacks access: %w", name, strings.Join(acts, " and "), who.Login, problems)
	}
	return now, nil
}

// trackerAccount reads the account of an identity of the tracker, and checks
// that it sees the team, when the tracker uses it.
func (c *Call) trackerAccount(ctx context.Context, cfg *config.Config, name string) (account, error) {
	client, err := c.linear(cfg, name)
	if err != nil {
		return account{}, err
	}
	who, err := client.Viewer(ctx)
	if err != nil {
		return account{}, fmt.Errorf("the identity %s, whose credential is the secret %s: %w", name, cfg.Identities[name].Secret, err)
	}
	if name != cfg.Tracker.Identity && name != cfg.Tracker.SetupIdentity {
		return account{Login: who}, nil
	}
	teams, err := client.Teams(ctx)
	if err != nil {
		return account{}, err
	}
	if _, err := linear.TeamOf(teams, cfg.Tracker.Team); err != nil {
		return account{}, fmt.Errorf("the identity %s: %w", name, err)
	}
	return account{Login: who}, nil
}
