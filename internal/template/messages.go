package template

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

//go:embed messages
var messageFS embed.FS

// messageVars are the variables of each message.
var messageVars = map[string][]string{
	"status": {"state", "stage", "agent", "step", "blockers", "pulls", "ignored", "tokens", "run"},
	"stop":   {"stage", "reason", "label", "tokens", "run"},
	"note":   {"stage", "text"},
	"spec":   {"issue", "spec", "plan", "tasks"},
	"commit": {"title", "prefix", "subject", "body"},
	"pr":     {"title", "body"},
	"review": {"body", "findings"},
}

var variable = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)

// Message fills the message with the name, for the workspace at root: its
// templates/<name>.md, or the built-in one. A variable that vars lacks is
// empty, and a line whose variables are all empty is left out, so that a
// message needs no logic. A file that names another variable is an error.
func Message(root, name string, vars map[string]string) (string, error) {
	known, ok := messageVars[name]
	if !ok {
		return "", fmt.Errorf("no message %s", name)
	}
	for v := range vars {
		if !slices.Contains(known, v) {
			return "", fmt.Errorf("the message %s has no variable %s", name, v)
		}
	}
	file := filepath.Join("templates", name+".md")
	b, err := os.ReadFile(filepath.Join(root, file))
	if errors.Is(err, fs.ErrNotExist) {
		file = "the built-in " + name + ".md"
		b, err = messageFS.ReadFile("messages/" + name + ".md")
	}
	if err != nil {
		return "", err
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		found, filled := false, false
		var bad error
		// What a value holds is not read as a variable.
		line = variable.ReplaceAllStringFunc(line, func(m string) string {
			v := variable.FindStringSubmatch(m)[1]
			if !slices.Contains(known, v) {
				bad = fmt.Errorf("%s: {{%s}} is not a variable of the message; it has: %s", file, v, strings.Join(known, ", "))
			}
			found = true
			filled = filled || vars[v] != ""
			return vars[v]
		})
		if bad != nil {
			return "", bad
		}
		if !found || filled {
			out = append(out, line)
		}
	}
	return blankLines.ReplaceAllString(strings.TrimSpace(strings.Join(out, "\n")), "\n\n") + "\n", nil
}

// blankLines are the lines that the lines left out leave.
var blankLines = regexp.MustCompile(`\n{3,}`)
