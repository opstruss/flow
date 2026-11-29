// Command opstruss-flow sets up and checks a workspace of OpsTruss Flow, and
// runs the tasks that the plugins of its catalog call.
package main

import (
	"os"

	"github.com/opstruss/flow/internal/cli"
)

func main() {
	os.Exit(cli.Main())
}
