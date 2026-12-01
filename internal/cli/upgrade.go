package cli

import (
	"fmt"
	"io"

	"github.com/opstruss/flow/internal/catalog"
	"github.com/opstruss/flow/internal/version"
)

// upgradeCmd moves a workspace to the version of the program: to its catalog.
// opstruss-flow.yaml has one version so far, which stays as it is.
func upgradeCmd(args []string, stdout, stderr io.Writer) int {
	fs := flags("upgrade", "[-C dir]", stderr)
	dir := fs.String("C", ".", "run as if opstruss-flow started in `dir`")
	rest, err := parse(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(rest) > 0 {
		fs.Usage()
		return exitUsage
	}
	st, err := catalog.Look(*dir)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	case st.Missing:
		fmt.Fprintf(stderr, "opstruss-flow: no %s/ here, which opstruss-flow init writes; a workspace of init --dev uses the catalog of its clone\n", catalog.Dir)
		return exitFailure
	case st.Same:
		fmt.Fprintf(stdout, "kept   %s/, the catalog of opstruss-flow %s\n", catalog.Dir, version.Version)
		return exitOK
	}
	if err := catalog.Write(*dir); err != nil {
		fmt.Fprintf(stderr, "opstruss-flow: %v\n", err)
		return exitFailure
	}
	was := ""
	if st.Version != "" && st.Version != version.Version {
		was = ", in place of " + st.Version
	}
	fmt.Fprintf(stdout, "wrote  %s/, the catalog of opstruss-flow %s%s\n\nNext:\n  1. opstruss up -d\n", catalog.Dir, version.Version, was)
	return exitOK
}
