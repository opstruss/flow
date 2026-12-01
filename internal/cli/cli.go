// Package cli is the command line of opstruss-flow, and the only package
// that writes to the terminal.
package cli

import (
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/opstruss/flow/internal/catalog"
	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/plugin"
	"github.com/opstruss/flow/internal/version"
)

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

const usage = `opstruss-flow sets up and checks a workspace of OpsTruss Flow, which takes
issues from a tracker to merged changes; opstruss up -d runs it.

Usage:
  opstruss-flow <command> [flags]

Commands:
  init [dir]   make a workspace, or add what a folder lacks, without writing over a file
  validate     check opstruss-flow.yaml, without the daemon
  upgrade      move the workspace to this version of opstruss-flow
  version      print the version, and the version of opstruss-flow.yaml that it reads

Run opstruss-flow <command> -h for the flags of a command.
`

// Main runs the command line of the process, and returns its exit code.
func Main() int {
	return Run(os.Args[1:], os.Stdout, os.Stderr)
}

// Run runs the command line with the arguments after the name of the
// program.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "-v", "--version":
		return versionCmd(nil, stdout, stderr)
	case "version":
		return versionCmd(args[1:], stdout, stderr)
	case "validate":
		return validateCmd(args[1:], stdout, stderr)
	case "init":
		return initCmd(args[1:], stdout, stderr)
	case "upgrade":
		return upgradeCmd(args[1:], stdout, stderr)
	case "plugin":
		// Hidden: only the manifests of the catalog call it.
		err := plugin.Main(args[1:], stdout)
		var ue *plugin.UsageError
		switch {
		case err == nil:
			return exitOK
		case errors.As(err, &ue):
			fmt.Fprintln(stderr, err)
			return exitUsage
		}
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	fmt.Fprintf(stderr, "opstruss-flow: unknown command %q\n\n%s", args[0], usage)
	return exitUsage
}

// flags makes the flag set of a command, which writes its errors and help
// to stderr.
func flags(name, args string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: opstruss-flow %s %s\n", name, args)
		fs.PrintDefaults()
	}
	return fs
}

// parse reads the flags, and the arguments around them, as the help of
// each command writes them: flags may come after an argument too.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return rest, nil
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
}

func versionCmd(args []string, stdout, stderr io.Writer) int {
	fs := flags("version", "[--json]", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(rest) > 0 {
		fs.Usage()
		return exitUsage
	}
	if *asJSON {
		b, _ := json.Marshal(map[string]any{"version": version.Version, "config": version.Config})
		fmt.Fprintf(stdout, "%s\n", b)
		return exitOK
	}
	fmt.Fprintf(stdout, "opstruss-flow %s\nreads opstruss-flow.yaml version %d\n", version.Version, version.Config)
	return exitOK
}

func validateCmd(args []string, stdout, stderr io.Writer) int {
	fs := flags("validate", "[-C dir] [file]", stderr)
	dir := fs.String("C", ".", "run as if opstruss-flow started in `dir`")
	asJSON := fs.Bool("json", false, "print JSON")
	rest, err := parse(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(rest) > 1 {
		fs.Usage()
		return exitUsage
	}
	file := "opstruss-flow.yaml"
	if len(rest) == 1 {
		file = rest[0]
	}
	path := file
	if !filepath.IsAbs(path) {
		path = filepath.Join(*dir, file)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "opstruss-flow: %s: no such file; opstruss-flow init makes a workspace\n", path)
		} else {
			fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		}
		return exitFailure
	}
	_, err = config.LoadYAML(data)
	var errs config.Errors
	if err != nil && !errors.As(err, &errs) {
		fmt.Fprintf(stderr, "opstruss-flow: %s: %v\n", path, err)
		return exitFailure
	}
	// A catalog of another version refuses every call.
	st, err := catalog.Look(filepath.Dir(path))
	if err != nil {
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	}
	other := ""
	if !st.Missing && st.Version != version.Version {
		other = another(st)
	}
	if *asJSON {
		type item struct {
			Path    string `json:"path,omitempty"`
			Line    int    `json:"line,omitzero"`
			Message string `json:"message"`
		}
		out := struct {
			Valid  bool   `json:"valid"`
			Errors []item `json:"errors"`
		}{Valid: len(errs) == 0 && other == "", Errors: []item{}}
		for _, e := range errs {
			p := ""
			if e.Path != "" {
				p = config.Display(e.Path)
			}
			out.Errors = append(out.Errors, item{p, e.Line, e.Msg})
		}
		if other != "" {
			out.Errors = append(out.Errors, item{Path: catalog.Dir, Message: other})
		}
		b, _ := json.Marshal(out)
		fmt.Fprintf(stdout, "%s\n", b)
	} else {
		for _, e := range errs {
			where := file
			if e.Line > 0 {
				where = fmt.Sprintf("%s:%d", file, e.Line)
			}
			fmt.Fprintf(stdout, "%s: %s\n", where, e.Error())
		}
		if len(errs) == 0 {
			fmt.Fprintf(stdout, "%s: valid\n", file)
		}
		if other != "" {
			fmt.Fprintf(stdout, "%s: %s\n", catalog.Dir, other)
		}
	}
	if len(errs) > 0 || other != "" {
		return exitFailure
	}
	return exitOK
}

// repoFlags collects --repo name=url.
type repoFlags []string

func (r *repoFlags) String() string { return strings.Join(*r, ",") }

func (r *repoFlags) Set(v string) error {
	*r = append(*r, v)
	return nil
}
