// Package childenv is the environment of the programs that the flow starts:
// git, opstruss, orca, and the setup and checks of the repositories, whose
// code is not to be trusted with more than it needs.
package childenv

import (
	"os"
	"strings"
)

// Environ is the environment of the process without what OpsTruss gives a
// task. INPUT_* holds the inputs of the task, the credentials of the
// workspace among them, and OPSTRUSS_INPUTS names a file with the same.
func Environ() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "INPUT_") && !strings.HasPrefix(kv, "OPSTRUSS_") {
			env = append(env, kv)
		}
	}
	return env
}
