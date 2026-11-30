package childenv

import (
	"slices"
	"strings"
	"testing"
)

func TestEnviron(t *testing.T) {
	for k, v := range map[string]string{"INPUT_CREDENTIALS": `{"linear":"lin_api_x"}`, "OPSTRUSS_INPUTS": "/tmp/inputs.json", "OPSTRUSS_RUN": "r", "HOME": "/home/me"} {
		t.Setenv(k, v)
	}
	env := Environ()
	if all := strings.Join(env, "\n"); strings.Contains(all, "lin_api_x") || strings.Contains(all, "OPSTRUSS_") || !slices.Contains(env, "HOME=/home/me") {
		t.Errorf("got %s", all)
	}
}
