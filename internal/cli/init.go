package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/opstruss/flow/internal/catalog"
	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/template"
	"github.com/opstruss/flow/internal/version"
)

var (
	repoNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	nonName         = regexp.MustCompile(`[^a-z0-9_-]+`)
)

func initCmd(args []string, stdout, stderr io.Writer) int {
	fs := flags("init", "[dir] [--team KEY] [--repo name=url]... [--name name] [--listen host:port] [--dev path]", stderr)
	team := fs.String("team", "", "the `key` of the team in the tracker, as ENG")
	var repos repoFlags
	fs.Var(&repos, "repo", "a repository of the product, as `name=url`; again for each")
	name := fs.String("name", "", "the `name` of the product; the name of dir without it")
	listen := fs.String("listen", "127.0.0.1:8765", "where the daemon of the workspace serves its webhook, as `host:port`")
	dev := fs.String("dev", "", "use the catalog of a clone of OpsTruss Flow at `path`, to develop it with a binary of go build")
	rest, err := parse(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(rest) > 1 {
		fs.Usage()
		return exitUsage
	}
	dir := "."
	if len(rest) == 1 {
		dir = rest[0]
	}
	data, err := initData(dir, *name, *team, *listen, *dev, repos)
	if err != nil {
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	}
	files, err := template.InitFiles(data)
	if err != nil {
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	}
	for _, f := range files {
		path := filepath.Join(dir, f.Path)
		switch err := writeNew(path, f.Content); {
		case errors.Is(err, iofs.ErrExist):
			fmt.Fprintf(stdout, "kept   %s\n", f.Path)
			if f.Path == ".gitignore" && !ignoresState(path) {
				fmt.Fprintf(stdout, "       add .opstruss/ to it: the state of OpsTruss stays out of git\n")
			}
		case err != nil:
			fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
			return exitFailure
		default:
			fmt.Fprintf(stdout, "wrote  %s\n", f.Path)
		}
	}
	if err := initCatalog(dir, stdout); err != nil {
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	}
	fmt.Fprint(stdout, "\nNext:\n")
	step := 1
	if strings.Contains(data.Team, "<") || len(repos) == 0 {
		fmt.Fprintf(stdout, "  %d. fill in opstruss-flow.yaml what opstruss-flow validate names\n", step)
		step++
	}
	fmt.Fprintf(stdout, "  %d. set LINEAR_API_KEY, GH_AUTHOR_TOKEN, GH_REVIEWER_TOKEN, and FLOW_HOOK_SECRET,\n"+
		"     the secrets of opstruss.yaml\n", step)
	fmt.Fprintf(stdout, "  %d. opstruss up -d\n", step+1)
	return exitOK
}

// initCatalog writes the catalog of this version into a workspace that uses
// it, and that has none.
func initCatalog(dir string, stdout io.Writer) error {
	b, err := os.ReadFile(filepath.Join(dir, "opstruss.yaml"))
	if err != nil || !usesCatalog.Match(b) {
		return err
	}
	st, err := catalog.Look(dir)
	switch {
	case err != nil:
		return err
	case st.Missing:
		fmt.Fprintf(stdout, "wrote  %s/, the catalog of opstruss-flow %s\n", catalog.Dir, version.Version)
		return catalog.Write(dir)
	}
	fmt.Fprintf(stdout, "kept   %s/\n", catalog.Dir)
	if !st.Same {
		fmt.Fprintf(stdout, "       %s\n", another(st))
	}
	return nil
}

// usesCatalog matches an opstruss.yaml that uses the catalog in the
// workspace.
var usesCatalog = regexp.MustCompile(`(?m)^\s*flow:\s*["']?` + regexp.QuoteMeta(catalog.Uses) + `["']?\s*(#.*)?$`)

// another says that the catalog of a workspace is not the one of this
// version.
func another(st catalog.State) string {
	is := "not as opstruss-flow " + version.Version + " writes it"
	if st.Version != version.Version {
		is = "of " + cmp.Or(st.Version, "another version") + ", and this is opstruss-flow " + version.Version
	}
	return "it is " + is + ": opstruss-flow upgrade writes it anew"
}

// initData is what init writes, from its flags.
func initData(dir, name, team, listen, dev string, repos []string) (template.Init, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return template.Init{}, err
	}
	if name == "" {
		name = strings.Trim(nonName.ReplaceAllString(strings.ToLower(filepath.Base(abs)), "-"), "-_")
		if name == "" || name[0] < 'a' || name[0] > 'z' {
			name = strings.TrimSuffix("product-"+name, "-")
		}
	}
	if !repoNamePattern.MatchString(name) {
		return template.Init{}, fmt.Errorf("--name %q is not a name: lowercase letters, digits, - and _, from a letter", name)
	}
	if team == "" {
		team = "<TEAM>"
	} else if !regexp.MustCompile(`^[A-Z][A-Z0-9]*$`).MatchString(team) {
		return template.Init{}, fmt.Errorf("--team %q is not the key of a team: uppercase letters and digits, as ENG", team)
	}
	data := template.Init{Name: name, Team: team, Listen: listen}
	seen := map[string]bool{}
	for _, r := range repos {
		n, url, ok := strings.Cut(r, "=")
		if !ok || !repoNamePattern.MatchString(n) {
			return template.Init{}, fmt.Errorf("--repo %q is not name=url, as app=https://github.com/acme/app.git", r)
		}
		if _, _, err := config.ParseRepoURL(url); err != nil {
			return template.Init{}, fmt.Errorf("--repo %s: %v", n, err)
		}
		if seen[n] {
			return template.Init{}, fmt.Errorf("--repo %s twice", n)
		}
		seen[n] = true
		data.Repos = append(data.Repos, template.Repo{Name: n, URL: url})
	}
	if len(data.Repos) == 0 {
		data.Repos = []template.Repo{{Name: "app", URL: "https://github.com/<owner>/<repo>.git"}}
	}
	switch {
	case dev != "":
		uses, err := devSource(abs, dev)
		if err != nil {
			return template.Init{}, err
		}
		data.Uses = uses
	default:
		data.Uses = catalog.Uses
	}
	return data, nil
}

// devSource is the source of uses: for a clone of OpsTruss Flow at path,
// relative to the workspace at dir when it can be.
func devSource(dir, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for _, f := range []string{"opstruss.catalog.yaml", "components/delivery/opstruss.yaml"} {
		if _, err := os.Stat(filepath.Join(abs, f)); err != nil {
			return "", fmt.Errorf("--dev %s: not a clone of OpsTruss Flow, which has %s", path, f)
		}
	}
	rel, err := filepath.Rel(dir, abs)
	if err != nil {
		return abs, nil
	}
	if !strings.HasPrefix(rel, ".") {
		rel = "./" + rel
	}
	return rel, nil
}

// writeNew writes a file that does not exist yet, with the directories
// above it, and fails with fs.ErrExist for one that does.
func writeNew(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	return errors.Join(err, f.Close())
}

// ignoresState reports whether a .gitignore leaves .opstruss/ out.
func ignoresState(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		switch strings.TrimSpace(l) {
		case ".opstruss", ".opstruss/", "/.opstruss", "/.opstruss/":
			return true
		}
	}
	return false
}
