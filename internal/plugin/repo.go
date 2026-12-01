package plugin

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/forge"
	"github.com/opstruss/flow/internal/setup"
	"github.com/opstruss/flow/internal/workspace"
)

// repoOut are the outputs of the unit repo.
type repoOut struct {
	Digest        string `json:"digest"`
	Path          string `json:"path"`
	DefaultBranch string `json:"default_branch"`
	Visibility    string `json:"visibility"`
	// PullTemplate is the template of pull requests that the owner gives the
	// repositories that have none.
	PullTemplate string `json:"pull_template"`
}

// lookRepo finds out what the clone of a repository lacks, and what the forge
// says of the repository.
func lookRepo(ctx context.Context, c *Call) (*setup.Plan, error) {
	cfg, err := c.Config()
	if err != nil {
		return nil, err
	}
	var name, root string
	var last repoOut
	if err := c.inputs(map[string]any{"name": &name, "root": &root}); err != nil {
		return nil, err
	}
	if err := c.last(&last); err != nil {
		return nil, err
	}
	repo := cfg.Repos[name]
	if repo == nil {
		return nil, fmt.Errorf("no repository %q", name)
	}
	identity := cmp.Or(cfg.IdentityFor("author", ""), cfg.IdentityFor("reviewer", ""), cfg.IdentityFor("merger", ""))
	if identity == "" {
		return nil, fmt.Errorf("no identity in defaults reads repos.%s", name)
	}
	at, err := forgeRepo(cfg, name)
	if err != nil {
		return nil, err
	}
	f, err := c.forge(ctx, cfg, identity)
	if err != nil {
		return nil, err
	}
	about, err := f.Repository(ctx, at, repo.Base)
	if err != nil {
		return nil, fmt.Errorf("%s, as the identity %s: %w", at, identity, err)
	}
	switch {
	case about.Archived:
		return nil, fmt.Errorf("%s is archived: nothing can be pushed to it", at)
	case about.Default == "":
		return nil, fmt.Errorf("%s has no commits: push a first one", at)
	case repo.Base != "" && !about.Branch:
		return nil, fmt.Errorf("%s has no branch %s, which repos.%s.base names", at, repo.Base, name)
	}
	owners, err := f.PullTemplate(ctx, at.Owner)
	if err != nil {
		return nil, fmt.Errorf("the template of pull requests of %s: %w", at.Owner, err)
	}
	work, err := workDir(cfg, root)
	if err != nil {
		return nil, err
	}
	k, err := c.clone(ctx, cfg, workspace.Dirs{Root: root, Work: work}, name, about.Default, identity)
	if err != nil {
		return nil, err
	}
	state, err := k.State(ctx)
	if err != nil {
		return nil, err
	}
	out := repoOut{Digest: cfg.Digest(config.UnitRepo, name), Path: k.CloneDir(cfg, name), DefaultBranch: about.Default,
		Visibility: about.Visibility, PullTemplate: owners}
	p := &setup.Plan{}
	change := func(action, resource, to string) {
		p.Changes = append(p.Changes, setup.Change{Action: action, Resource: resource, To: to})
	}
	switch {
	case state.Missing:
		change(setup.Create, "clone of "+at.String(), out.Path)
	case repo.Path == "" && state.Origin != k.URL:
		change(setup.Update, "clone: origin "+k.URL, k.URL)
	}
	if last.Digest != "" {
		for _, v := range []struct{ what, before, now string }{
			{"clone", last.Path, out.Path}, {"default branch", last.DefaultBranch, out.DefaultBranch}, {"visibility", last.Visibility, out.Visibility},
		} {
			if v.before != v.now && !state.Missing {
				change(setup.Update, v.what+": "+v.now, v.now)
			}
		}
		if last.PullTemplate != out.PullTemplate {
			change(setup.Update, "the template of pull requests of "+at.Owner, out.PullTemplate)
		}
	}
	p.Apply = func(ctx context.Context, tell func(setup.Change)) (any, error) {
		for _, ch := range p.Changes {
			tell(ch)
		}
		if err := k.Make(ctx); err != nil {
			return nil, err
		}
		return out, c.reportTemplates(ctx, cfg, k, at, out)
	}
	return p, nil
}

// reportTemplates tells for which types of issues the template of pull
// requests is not clear, since the repository has several.
func (c *Call) reportTemplates(ctx context.Context, cfg *config.Config, k workspace.Clone, at forge.Repo, out repoOut) error {
	var types, several []string
	for _, typ := range slices.Sorted(maps.Keys(cfg.Types)) {
		_, unclear, err := k.Templates(ctx, cfg, k.Name, out.DefaultBranch, out.PullTemplate, typ, core.Prefix(cfg, typ))
		if err != nil {
			return err
		}
		if len(unclear) > 0 {
			types, several = append(types, typ), unclear
		}
	}
	if len(types) > 0 {
		c.logf("%s has the templates of pull requests %s, and none is named for the types %s, which get none: write one of them as repos.%s.pr_template, or name them for types",
			at, strings.Join(several, ", "), strings.Join(types, ", "), k.Name)
	}
	return nil
}
